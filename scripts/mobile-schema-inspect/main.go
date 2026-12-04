// Inspect database metadata; migrations require the explicit apply flag.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

func main() {
	configPath := flag.String("config", "conf/app.conf", "configuration to read")
	apply := flag.Bool("apply-mobile-schema", false, "apply and verify the reviewed mobile-only migration")
	applySetting := flag.Bool("apply-setting-storage", false, "apply and verify the upstream setting storage column")
	clientId := flag.String("mobile-client-id", "", "read only public mobile eligibility settings for this client")
	setupInfo := flag.Bool("mobile-setup-info", false, "read application, organization and signing certificate metadata")
	smsInfo := flag.Bool("mobile-sms-info", false, "read mobile SMS configuration without credentials or phone numbers")
	backgroundInfo := flag.Bool("background-info", false, "read only counts of configured outbound background jobs")
	enableSms := flag.Bool("enable-mobile-sms", false, "attach the reviewed Aliyun SMS provider to app-mobile and enable verification code login")
	bindPhone := flag.Bool("bind-mobile-test-phone", false, "bind the user-confirmed phone number to organization_hn/liuhao")
	createMobile := flag.Bool("create-mobile-application", false, "create the authorized business mobile application")
	createTestUser := flag.Bool("create-mobile-test-user", false, "create one authorized temporary test account")
	renameTestUser := flag.Bool("rename-mobile-test-user", false, "rename the specific temporary mobile test account to liuhao")
	setTestPassword := flag.Bool("set-mobile-test-password", false, "change the liuhao test account password from stdin")
	flag.Parse()
	if (*apply && *applySetting) || (*createMobile && (*apply || *applySetting || *setupInfo)) {
		fail("apply one migration at a time")
	}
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
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !*apply && !*applySetting && !*createMobile && !*createTestUser && !*renameTestUser && !*setTestPassword && !*enableSms && !*bindPhone})
	if err != nil {
		fail("cannot open transaction: " + err.Error())
	}
	defer tx.Rollback()
	if *backgroundInfo {
		if *apply || *applySetting || *createMobile || *createTestUser || *renameTestUser || *setTestPassword || *enableSms {
			fail("background inspection must be read only")
		}
		var logProviders, enabledSyncers, enabledWebhooks int
		err = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM public.provider WHERE category='Log' AND coalesce(state,'')<>'Disabled'),(SELECT count(*) FROM public.syncer WHERE is_enabled=true),(SELECT count(*) FROM public.webhook WHERE is_enabled=true)`).Scan(&logProviders, &enabledSyncers, &enabledWebhooks)
		if err != nil {
			fail("background configuration query failed: " + err.Error())
		}
		fmt.Printf("active_log_providers=%d enabled_syncers=%d enabled_webhooks=%d\n", logProviders, enabledSyncers, enabledWebhooks)
		return
	}
	if *bindPhone {
		if *apply || *applySetting || *createMobile || *createTestUser || *renameTestUser || *setTestPassword || *enableSms || settings["tableNamePrefix"] != "" {
			fail("phone binding requires the reviewed database and no other operation")
		}
		if err = bindMobileTestPhone(ctx, tx); err != nil {
			_ = tx.Rollback()
			fail("phone binding rolled back: " + err.Error())
		}
		if err = tx.Commit(); err != nil {
			fail("phone binding commit failed: " + err.Error())
		}
		fmt.Println("Bound the user-confirmed CN phone to organization_hn/liuhao; no phone number printed.")
		return
	}
	if *enableSms {
		if *apply || *applySetting || *createMobile || *createTestUser || *renameTestUser || *setTestPassword || settings["tableNamePrefix"] != "" {
			fail("SMS enablement requires the reviewed database and no other operation")
		}
		if err = enableMobileSms(ctx, tx); err != nil {
			_ = tx.Rollback()
			fail("SMS enablement rolled back: " + err.Error())
		}
		if err = tx.Commit(); err != nil {
			fail("SMS enablement commit failed: " + err.Error())
		}
		fmt.Println("Enabled Aliyun SMS provider and verification-code sign-in for admin/app-mobile.")
		return
	}
	if *smsInfo {
		if *apply || *applySetting || *createMobile || *createTestUser || *renameTestUser || *setTestPassword {
			fail("SMS inspection must be read only")
		}
		var data string
		err = tx.QueryRowContext(ctx, `SELECT json_build_object(
		'application',(SELECT json_build_object('name',name,'organization',organization,'grantTypes',grant_types,'signinMethods',signin_methods,'providers',providers,'enableCodeSignin',enable_code_signin) FROM public.application WHERE owner='admin' AND name='app-mobile'),
		'smsProviders',(SELECT json_agg(json_build_object('owner',owner,'name',name,'type',type,'hasClientId',coalesce(client_id,'')<>'','hasClientSecret',coalesce(client_secret,'')<>'','hasSignName',coalesce(sign_name,'')<>'','hasTemplateCode',coalesce(template_code,'')<>'')) FROM public.provider WHERE category='SMS'),
		'testUser',(SELECT json_build_object('name',name,'hasPhone',coalesce(phone,'')<>'','countryCode',country_code) FROM public."user" WHERE owner='organization_hn' AND name='liuhao'),
		'recentSmsRecords',(SELECT count(*) FROM public.verification_record WHERE owner='organization_hn' AND provider='provider_sms_aliyun_sms' AND "time">extract(epoch from now())-180)
		)::text`).Scan(&data)
		if err != nil {
			fail("SMS metadata query failed: " + err.Error())
		}
		fmt.Println(data)
		return
	}
	if *setTestPassword {
		if *apply || *applySetting || *createMobile || *createTestUser || *renameTestUser || settings["tableNamePrefix"] != "" {
			fail("password change requires the reviewed database and no other operation")
		}
		passwordBytes, err := io.ReadAll(io.LimitReader(os.Stdin, 1024))
		if err != nil {
			fail("cannot read password")
		}
		password := strings.TrimRight(string(passwordBytes), "\r\n")
		if password == "" {
			fail("password is empty")
		}
		if err = setMobileTestPassword(ctx, tx, password); err != nil {
			_ = tx.Rollback()
			fail("password change rolled back: " + err.Error())
		}
		if err = tx.Commit(); err != nil {
			fail("password change commit failed: " + err.Error())
		}
		fmt.Println("Updated organization_hn/liuhao password and expired prior test tokens; hash verified.")
		return
	}
	if *renameTestUser {
		if *apply || *applySetting || *createMobile || *createTestUser || settings["tableNamePrefix"] != "" {
			fail("rename requires the reviewed database and no other operation")
		}
		if err = renameMobileTestUser(ctx, tx); err != nil {
			_ = tx.Rollback()
			fail("test account rename rolled back: " + err.Error())
		}
		if err = tx.Commit(); err != nil {
			fail("test account rename commit failed: " + err.Error())
		}
		fmt.Println("Renamed the test account to organization_hn/liuhao and expired its previous test session.")
		return
	}
	if *createTestUser {
		if *apply || *applySetting || *createMobile || settings["tableNamePrefix"] != "" {
			fail("test user creation requires the reviewed database and no other operation")
		}
		username, password, err := createMobileTestUser(ctx, tx)
		if err != nil {
			_ = tx.Rollback()
			fail("test account creation rolled back: " + err.Error())
		}
		if err = tx.Commit(); err != nil {
			fail("test account commit failed: " + err.Error())
		}
		fmt.Printf("TEST_USERNAME=%s\nTEST_PASSWORD=%s\n", username, password)
		return
	}
	if *createMobile {
		if settings["tableNamePrefix"] != "" || *clientId != "b57b8f375cb55c5498423212be543d0f" {
			fail("creation requires the reviewed client ID and no table prefix")
		}
		if err = createMobileApplication(ctx, tx, *clientId); err != nil {
			_ = tx.Rollback()
			fail("application creation rolled back: " + err.Error())
		}
		if err = tx.Commit(); err != nil {
			fail("application commit failed: " + err.Error())
		}
		fmt.Println("Created admin/app-mobile in organization_hn with the requested Client ID; password login, RS256 JWT, 1h access, 168h refresh and refresh rotation enabled. Client secret was generated and not printed.")
		return
	}
	if *setupInfo {
		if *apply || *applySetting {
			fail("setup inspection must be read only")
		}
		var data string
		err = tx.QueryRowContext(ctx, `SELECT json_build_object(
		'applications', (SELECT json_agg(json_build_object('owner',owner,'name',name,'organization',organization,'clientId',client_id,'cert',cert,'tokenFormat',token_format,'tokenSigningMethod',token_signing_method,'signinMethods',signin_methods,'grantTypes',grant_types,'scopes',scopes,'enablePassword',enable_password,'enableCodeSignin',enable_code_signin,'disableSignin',disable_signin)) FROM public.application),
		'organizations', (SELECT json_agg(json_build_object('owner',o.owner,'name',o.name,'displayName',o.display_name,'disableSignin',o.disable_signin,'userCount',(SELECT count(*) FROM public."user" u WHERE u.owner=o.name AND NOT coalesce(u.is_deleted,false)))) FROM public.organization o),
		'certs', (SELECT json_agg(json_build_object('owner',owner,'name',name,'type',type)) FROM public.cert),
		'providers', (SELECT json_agg(json_build_object('owner',owner,'name',name,'category',category,'type',type)) FROM public.provider)
		)::text`).Scan(&data)
		if err != nil {
			fail("setup metadata query failed: " + err.Error())
		}
		fmt.Println(data)
		return
	}
	if *clientId != "" {
		if *apply || *applySetting || settings["tableNamePrefix"] != "" {
			fail("client inspection requires read-only mode and an empty table prefix")
		}
		rows, err := tx.QueryContext(ctx, `SELECT a.name,a.organization,a.disable_signin,a.disable_refresh_rotation,a.expire_in_hours,a.refresh_expire_in_hours,a.grant_types,a.scopes,o.disable_signin AS organization_disable_signin FROM public.application a LEFT JOIN public.organization o ON o.owner=a.owner AND o.name=a.organization WHERE a.client_id=$1`, *clientId)
		if err != nil {
			fail("client settings query failed: " + err.Error())
		}
		defer rows.Close()
		columns, _ := rows.Columns()
		for rows.Next() {
			values := make([]interface{}, len(columns))
			refs := make([]interface{}, len(columns))
			for i := range values {
				refs[i] = &values[i]
			}
			if err = rows.Scan(refs...); err != nil {
				fail("cannot read client settings")
			}
			result := map[string]interface{}{}
			for i, column := range columns {
				if value, ok := values[i].([]byte); ok {
					values[i] = string(value)
				}
				result[column] = values[i]
			}
			if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
				fail("cannot output client settings")
			}
		}
		if rows.Err() != nil {
			fail("client settings read failed")
		}
		return
	}
	if *applySetting {
		if settings["tableNamePrefix"] != "" {
			fail("reviewed migration requires an empty table prefix")
		}
		if err = applySettingStorage(ctx, tx); err != nil {
			_ = tx.Rollback()
			fail("setting migration rolled back: " + err.Error())
		}
		if err = tx.Commit(); err != nil {
			fail("setting migration commit failed: " + err.Error())
		}
		fmt.Println("Committed and verified public.setting.default_storage_provider varchar(100); all Setting model columns are readable.")
		return
	}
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
	names := []string{"setting", "user", "application", "organization", "provider", "token", "mobile_session", "mobile_wechat_binding", "mobile_binding_ticket", "mobile_rate_limit"}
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

func applySettingStorage(ctx context.Context, tx *sql.Tx) error {
	var database, schema string
	if err := tx.QueryRowContext(ctx, `SELECT current_database(), current_schema()`).Scan(&database, &schema); err != nil {
		return err
	}
	if database != "casdoor" || schema != "public" {
		return fmt.Errorf("target does not match the inspected casdoor/public database")
	}
	data, err := os.ReadFile("docs/migrations/setting-default-storage-postgres.sql")
	if err != nil {
		return err
	}
	ddl := strings.Replace(string(data), "BEGIN;", "", 1)
	ddl = strings.Replace(ddl, "COMMIT;", "", 1)
	if _, err = tx.ExecContext(ctx, ddl); err != nil {
		return err
	}
	var sqlType string
	var nullable bool
	var defaultValue sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT format_type(a.atttypid,a.atttypmod), NOT a.attnotnull, pg_get_expr(d.adbin,d.adrelid) FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum WHERE a.attrelid='public.setting'::regclass AND a.attname='default_storage_provider' AND NOT a.attisdropped`).Scan(&sqlType, &nullable, &defaultValue); err != nil {
		return err
	}
	if sqlType != "character varying(100)" || !nullable || defaultValue.Valid {
		return fmt.Errorf("unexpected default_storage_provider type, nullability or default")
	}
	rows, err := tx.QueryContext(ctx, `SELECT owner,name,created_time,updated_time,db_max_open_conns,db_max_idle_conns,db_conn_max_lifetime,record_retention_days,show_cloud_promotion,default_email_provider,default_storage_provider,custom_html_allowed_tags,custom_html_allowed_urls,head_html,license FROM public.setting LIMIT 0`)
	if err != nil {
		return err
	}
	return rows.Close()
}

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
