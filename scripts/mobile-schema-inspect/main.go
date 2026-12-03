// Inspect database metadata; migrations require the explicit apply flag.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

func main() {
	configPath := flag.String("config", "conf/app.conf", "configuration to read")
	apply := flag.Bool("apply-mobile-schema", false, "apply and verify the reviewed mobile-only migration")
	flag.Parse()
	file, err := os.Open(*configPath)
	if err != nil {
		fail("cannot read configuration")
	}
	defer file.Close()
	settings := map[string]string{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok {
			settings[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), "\"")
		}
	}
	if scanner.Err() != nil {
		fail("cannot parse configuration")
	}
	for _, key := range []string{"driverName", "dataSourceName", "tableNamePrefix"} {
		if value, ok := os.LookupEnv(key); ok {
			settings[key] = value
		}
	}
	if settings["driverName"] != "postgres" {
		fail("this inspector requires PostgreSQL")
	}
	db, err := sql.Open("postgres", settings["dataSourceName"]+" connect_timeout=5")
	if err != nil {
		fail("cannot initialize database connection")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !*apply})
	if err != nil {
		fail("cannot open transaction: " + err.Error())
	}
	defer tx.Rollback()
	if *apply {
		if settings["tableNamePrefix"] != "" {
			fail("reviewed migration requires an empty table prefix")
		}
		if err = applyMobileSchema(ctx, tx); err != nil {
			_ = tx.Rollback()
			fail("migration rolled back: " + err.Error())
		}
		if err = tx.Commit(); err != nil {
			fail("migration commit failed: " + err.Error())
		}
		fmt.Println("Mobile schema migration committed: 4 tables, 29 columns, 4 primary keys and 7 secondary indexes verified.")
		return
	}
	queries := map[string]string{
		"database":    `SELECT current_database() AS database, current_schema() AS schema, current_setting('search_path') AS search_path, current_setting('transaction_read_only') AS read_only`,
		"columns":     `SELECT table_schema, table_name, column_name, data_type, udt_name, character_maximum_length, is_nullable, column_default FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ANY($1) ORDER BY table_name, ordinal_position`,
		"indexes":     `SELECT schemaname, tablename, indexname, indexdef FROM pg_indexes WHERE schemaname = current_schema() AND tablename = ANY($1) ORDER BY tablename, indexname`,
		"constraints": `SELECT n.nspname AS schema, c.relname AS table_name, con.conname, con.contype, pg_get_constraintdef(con.oid) AS definition FROM pg_constraint con JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relname = ANY($1) ORDER BY c.relname, con.conname`,
	}
	names := []string{"user", "application", "organization", "provider", "token", "mobile_session", "mobile_wechat_binding", "mobile_binding_ticket", "mobile_rate_limit"}
	for i := range names {
		names[i] = settings["tableNamePrefix"] + names[i]
	}
	// A PostgreSQL text[] parameter, composed solely from configured identifiers.
	array := "{"
	for i, name := range names {
		if i > 0 {
			array += ","
		}
		array += "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(name) + "\""
	}
	array += "}"
	result := map[string]interface{}{}
	for name, query := range queries {
		var rows *sql.Rows
		if name == "database" {
			rows, err = tx.QueryContext(ctx, query)
		} else {
			rows, err = tx.QueryContext(ctx, query, array)
		}
		if err != nil {
			fail("metadata query failed: " + err.Error())
		}
		columns, err := rows.Columns()
		if err != nil {
			fail("cannot read metadata columns")
		}
		values := []map[string]interface{}{}
		for rows.Next() {
			items := make([]interface{}, len(columns))
			refs := make([]interface{}, len(columns))
			for i := range items {
				refs[i] = &items[i]
			}
			if err = rows.Scan(refs...); err != nil {
				fail("cannot scan metadata")
			}
			row := map[string]interface{}{}
			for i, column := range columns {
				if b, ok := items[i].([]byte); ok {
					items[i] = string(b)
				}
				row[column] = items[i]
			}
			values = append(values, row)
		}
		if rows.Err() != nil {
			fail("metadata read failed")
		}
		rows.Close()
		result[name] = values
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err = encoder.Encode(result); err != nil {
		fail("cannot write metadata")
	}
}

func fail(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(1) }

func applyMobileSchema(ctx context.Context, tx *sql.Tx) error {
	var database, schema string
	if err := tx.QueryRowContext(ctx, `SELECT current_database(), current_schema()`).Scan(&database, &schema); err != nil {
		return err
	}
	if database != "casdoor" || schema != "public" {
		return fmt.Errorf("target does not match the inspected casdoor/public database")
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '5s'; SET LOCAL statement_timeout = '15s'`); err != nil {
		return err
	}
	data, err := os.ReadFile("docs/migrations/mobile-auth-postgres.sql")
	if err != nil {
		return err
	}
	ddl := string(data)
	// The outer transaction owns commit, so validation failures roll back all DDL.
	ddl = strings.Replace(ddl, "BEGIN;", "", 1)
	ddl = strings.Replace(ddl, "COMMIT;", "", 1)
	if _, err = tx.ExecContext(ctx, ddl); err != nil {
		return err
	}
	tables := regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS public\.(mobile_\w+) \((.*?)\);`).FindAllStringSubmatch(ddl, -1)
	if len(tables) != 4 {
		return fmt.Errorf("unexpected migration table count")
	}
	columnCount := 0
	for _, table := range tables {
		definitions := strings.Split(strings.TrimSpace(table[2]), ",\n")
		rows, err := tx.QueryContext(ctx, `SELECT a.attname, format_type(a.atttypid,a.atttypmod), a.attnotnull, pg_get_expr(d.adbin,d.adrelid) FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum WHERE a.attrelid=to_regclass($1) AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum`, "public."+table[1])
		if err != nil {
			return err
		}
		i := 0
		for rows.Next() {
			var name, sqlType string
			var notNull bool
			var defaultValue sql.NullString
			if err = rows.Scan(&name, &sqlType, &notNull, &defaultValue); err != nil {
				rows.Close()
				return err
			}
			definition := name + " " + strings.ReplaceAll(sqlType, "character varying", "varchar")
			if notNull {
				definition += " PRIMARY KEY"
			}
			if i >= len(definitions) || definition != strings.TrimSpace(definitions[i]) || defaultValue.Valid {
				rows.Close()
				return fmt.Errorf("unexpected column definition: %s.%s", table[1], name)
			}
			i++
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if i != len(definitions) {
			return fmt.Errorf("column count mismatch: %s", table[1])
		}
		columnCount += i
		var pk string
		if err = tx.QueryRowContext(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid=to_regclass($1) AND contype='p'`, "public."+table[1]).Scan(&pk); err != nil || pk != "PRIMARY KEY (id)" {
			return fmt.Errorf("primary key mismatch: %s", table[1])
		}
	}
	indexes := regexp.MustCompile(`CREATE (UNIQUE )?INDEX IF NOT EXISTS "([^"]+)" ON (public\.mobile_\w+)\((\w+)\);`).FindAllStringSubmatch(ddl, -1)
	if len(indexes) != 7 || columnCount != 29 {
		return fmt.Errorf("unexpected migration column/index count")
	}
	normalize := func(s string) string {
		s = strings.ReplaceAll(s, " USING btree", "")
		s = strings.ReplaceAll(s, "\"", "")
		return strings.Join(strings.Fields(strings.ReplaceAll(s, " (", "(")), " ")
	}
	for _, index := range indexes {
		var actual string
		if err = tx.QueryRowContext(ctx, `SELECT indexdef FROM pg_indexes WHERE schemaname='public' AND indexname=$1`, index[2]).Scan(&actual); err != nil {
			return err
		}
		expected := "CREATE " + index[1] + "INDEX " + index[2] + " ON " + index[3] + "(" + index[4] + ")"
		if normalize(actual) != normalize(expected) {
			return fmt.Errorf("index definition mismatch: %s", index[2])
		}
	}
	return nil
}
