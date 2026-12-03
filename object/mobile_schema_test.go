package object

import (
	"os"
	"strings"
	"testing"

	"github.com/xorm-io/xorm"
	"github.com/xorm-io/xorm/schemas"
)

// Validate the manually deployed schema against the actual PostgreSQL mapper,
// without connecting to a database or invoking application initialization.
func TestMobileSchemaMatchesMigration(t *testing.T) {
	engine, err := xorm.NewEngine("postgres", "host=localhost dbname=unused sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	data, err := os.ReadFile("../docs/migrations/mobile-auth-postgres.sql")
	if err != nil {
		t.Fatal(err)
	}
	ddl := string(data)
	for _, bean := range []interface{}{new(MobileSession), new(MobileWechatBinding), new(MobileBindingTicket), new(MobileRateLimit)} {
		table, err := engine.TableInfo(bean)
		if err != nil {
			t.Fatal(err)
		}
		_, body, ok := strings.Cut(ddl, "CREATE TABLE IF NOT EXISTS public."+table.Name+" (")
		if !ok {
			t.Fatalf("missing table %s", table.Name)
		}
		body, _, _ = strings.Cut(body, "\n);")
		lines := strings.Split(strings.TrimSpace(body), "\n")
		if len(lines) != len(table.Columns()) {
			t.Fatalf("column count mismatch for %s", table.Name)
		}
		for _, column := range table.Columns() {
			sqlType := strings.ToLower(engine.Dialect().SQLType(column))
			if sqlType == "bool" {
				sqlType = "boolean" // PostgreSQL accepts both spellings.
			}
			definition := column.Name + " " + sqlType
			if column.IsPrimaryKey {
				definition += " PRIMARY KEY"
			} else if !column.Nullable || column.Default != "" {
				t.Fatalf("unexpected nullability/default for %s.%s", table.Name, column.Name)
			}
			found := false
			for _, line := range lines {
				if strings.TrimSuffix(strings.TrimSpace(line), ",") == definition {
					found = true
				}
			}
			if !found {
				t.Errorf("migration missing exact definition for %s: %s", table.Name, definition)
			}
		}
		for _, index := range table.Indexes {
			prefix := "CREATE INDEX"
			if index.Type == schemas.UniqueType {
				prefix = "CREATE UNIQUE INDEX"
			}
			statement := prefix + " IF NOT EXISTS \"" + index.XName(table.Name) + "\" ON public." + table.Name + "(" + strings.Join(index.Cols, ",") + ");"
			if !strings.Contains(ddl, statement) {
				t.Errorf("migration missing index: %s", statement)
			}
		}
	}
}
