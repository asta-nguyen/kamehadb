package schema

import (
	"slices"
	"strings"
	"testing"
)

// dialectFixture covers every statement kind: create table (composite PK and
// index), drop table, add/drop column, type + nullable + default change, and
// index add/drop.
func dialectFixture() *DiffResult {
	oldDef, newDef := "0", "1"
	before := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{
		{
			ID: "app.users", Name: "users", Schema: "app",
			Columns: []ColumnSnapshot{
				{Name: "id", Type: "int", PrimaryKey: true},
				{Name: "score", Type: "int", Nullable: true, Default: &oldDef},
				{Name: "legacy", Type: "text", Nullable: true},
			},
			Indexes: []IndexSnapshot{{Name: "ix_old", Columns: []string{"legacy"}}},
		},
		{ID: "app.gone", Name: "gone", Schema: "app", Columns: []ColumnSnapshot{{Name: "id", Type: "int"}}},
	}}
	after := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{
		{
			ID: "app.users", Name: "users", Schema: "app",
			Columns: []ColumnSnapshot{
				{Name: "id", Type: "int", PrimaryKey: true},
				{Name: "score", Type: "bigint", Nullable: false, Default: &newDef},
				{Name: "email", Type: "varchar(255)", Nullable: true},
			},
			Indexes: []IndexSnapshot{{Name: "ix_email", Columns: []string{"email"}, Unique: true}},
		},
		{
			ID: "app.logs", Name: "logs", Schema: "app",
			Columns: []ColumnSnapshot{
				{Name: "a", Type: "int", PrimaryKey: true},
				{Name: "b", Type: "int", PrimaryKey: true},
			},
			Indexes: []IndexSnapshot{{Name: "ix_b", Columns: []string{"b"}}},
		},
	}}
	return CompareSnapshots(before, after)
}

func TestGenerateMigrationPerDialect(t *testing.T) {
	cases := []struct {
		dialect string
		want    []string
		notWant []string
	}{
		{
			dialect: DialectPostgres,
			want: []string{
				`ALTER TABLE "app"."users" ALTER COLUMN "score" TYPE bigint;`,
				`ALTER TABLE "app"."users" ALTER COLUMN "score" SET NOT NULL;`,
				`ALTER TABLE "app"."users" ALTER COLUMN "score" SET DEFAULT 1;`,
				`ALTER TABLE "app"."users" ADD COLUMN "email" varchar(255);`,
				`ALTER TABLE "app"."users" DROP COLUMN "legacy";`,
				`DROP INDEX IF EXISTS "app"."ix_old";`,
				`CREATE UNIQUE INDEX "ix_email" ON "app"."users" ("email");`,
				`PRIMARY KEY ("a", "b")`,
				`DROP TABLE IF EXISTS "app"."gone";`,
			},
		},
		{
			dialect: DialectMySQL,
			want: []string{
				"ALTER TABLE `app`.`users` MODIFY COLUMN `score` bigint NOT NULL DEFAULT 1;",
				"ALTER TABLE `app`.`users` ADD COLUMN `email` varchar(255);",
				"ALTER TABLE `app`.`users` DROP COLUMN `legacy`;",
				"DROP INDEX `ix_old` ON `app`.`users`;",
				"CREATE UNIQUE INDEX `ix_email` ON `app`.`users` (`email`);",
				"PRIMARY KEY (`a`, `b`)",
				"DROP TABLE IF EXISTS `app`.`gone`;",
			},
			notWant: []string{`"`, "ALTER COLUMN `score` TYPE", "SET NOT NULL"},
		},
		{
			dialect: DialectSQLServer,
			want: []string{
				"ALTER TABLE [app].[users] ALTER COLUMN [score] bigint NOT NULL;",
				"-- Drop the existing default constraint on [app].[users].[score] manually",
				"ALTER TABLE [app].[users] ADD DEFAULT 1 FOR [score];",
				"ALTER TABLE [app].[users] ADD [email] varchar(255);",
				"DROP INDEX IF EXISTS [ix_old] ON [app].[users];",
				"CREATE UNIQUE INDEX [ix_email] ON [app].[users] ([email]);",
				"PRIMARY KEY ([a], [b])",
			},
			notWant: []string{`"`, "ADD COLUMN", " TYPE "},
		},
		{
			dialect: DialectOracle,
			want: []string{
				`ALTER TABLE "app"."users" MODIFY ("score" bigint);`,
				`ALTER TABLE "app"."users" MODIFY ("score" NOT NULL);`,
				`ALTER TABLE "app"."users" MODIFY ("score" DEFAULT 1);`,
				`ALTER TABLE "app"."users" ADD ("email" varchar(255));`,
				`DROP INDEX "app"."ix_old";`,
				`CREATE UNIQUE INDEX "app"."ix_email" ON "app"."users" ("email");`,
				`DROP TABLE "app"."gone";`,
			},
			notWant: []string{"IF EXISTS", "ALTER COLUMN"},
		},
		{
			dialect: DialectClickHouse,
			want: []string{
				"ALTER TABLE `app`.`users` MODIFY COLUMN `score` bigint;",
				"ALTER TABLE `app`.`users` MODIFY COLUMN `score` DEFAULT 1;",
				"ALTER TABLE `app`.`users` ADD COLUMN `email` varchar(255);",
				"ALTER TABLE `app`.`users` DROP INDEX IF EXISTS `ix_old`;",
				"-- Add data-skipping index `ix_email`",
				"-- Review: the snapshot has no ENGINE, PARTITION BY or ORDER BY for `app`.`logs`",
				"-- ) ENGINE = MergeTree\n-- ORDER BY (`a`, `b`);",
			},
			notWant: []string{`"`, "NOT NULL", "PRIMARY KEY", "CREATE UNIQUE INDEX"},
		},
		{
			dialect: DialectSQLite,
			want: []string{
				`-- SQLite cannot alter type, nullable, default of "app"."users"."score" in place`,
				`ALTER TABLE "app"."users" ADD COLUMN "email" varchar(255);`,
				`ALTER TABLE "app"."users" DROP COLUMN "legacy";`,
				`DROP INDEX IF EXISTS "app"."ix_old";`,
			},
			notWant: []string{"ALTER COLUMN"},
		},
		{
			dialect: DialectDuckDB,
			want: []string{
				`ALTER TABLE "app"."users" ALTER COLUMN "score" TYPE bigint;`,
				`ALTER TABLE "app"."users" ALTER COLUMN "score" SET NOT NULL;`,
				`ALTER TABLE "app"."users" ALTER COLUMN "score" SET DEFAULT 1;`,
				`DROP INDEX IF EXISTS "app"."ix_old";`,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.dialect, func(t *testing.T) {
			m := GenerateMigration(dialectFixture(), tc.dialect)
			if m.Dialect != tc.dialect {
				t.Fatalf("dialect = %q", m.Dialect)
			}
			// Skip the header comment, which may contain any characters.
			joined := strings.Join(m.Statements[1:], "\n")
			for _, w := range tc.want {
				if !strings.Contains(joined, w) {
					t.Errorf("missing %q in:\n%s", w, joined)
				}
			}
			for _, nw := range tc.notWant {
				if strings.Contains(joined, nw) {
					t.Errorf("unexpected %q in:\n%s", nw, joined)
				}
			}
		})
	}
}

func TestGenerateMigrationMySQLDefaultOnly(t *testing.T) {
	d := "'a'"
	before := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{
		{ID: "db.t", Name: "t", Columns: []ColumnSnapshot{{Name: "c", Type: "text", Nullable: true}}},
	}}
	after := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{
		{ID: "db.t", Name: "t", Columns: []ColumnSnapshot{{Name: "c", Type: "text", Nullable: true, Default: &d}}},
	}}
	stmts := GenerateMigration(CompareSnapshots(before, after), DialectMySQL).Statements
	joined := strings.Join(stmts, "\n")
	// MySQL takes a TEXT default only as an expression in parentheses.
	if !slices.Contains(stmts, "ALTER TABLE `db`.`t` ALTER COLUMN `c` SET DEFAULT ('a');") || strings.Contains(joined, "MODIFY") {
		t.Fatalf("mysql default-only change:\n%s", joined)
	}
}

func TestGenerateMigrationMySQLDefaultOnlyVarchar(t *testing.T) {
	d := "'a'"
	before := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{
		{ID: "db.t", Name: "t", Columns: []ColumnSnapshot{{Name: "c", Type: "varchar(20)", Nullable: true}}},
	}}
	after := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{
		{ID: "db.t", Name: "t", Columns: []ColumnSnapshot{{Name: "c", Type: "varchar(20)", Nullable: true, Default: &d}}},
	}}
	stmts := GenerateMigration(CompareSnapshots(before, after), DialectMySQL).Statements
	if !slices.Contains(stmts, "ALTER TABLE `db`.`t` ALTER COLUMN `c` SET DEFAULT 'a';") {
		t.Fatalf("mysql varchar default-only change:\n%s", strings.Join(stmts, "\n"))
	}
}

// MySQL reports a literal default unquoted and an expression default with
// escaped quotes; the migration must turn both back into valid DDL.
func TestMySQLDefaultFromCatalog(t *testing.T) {
	cases := []struct {
		typ, kind, raw, want string
	}{
		{"varchar(20)", "literal", "pending", "'pending'"},
		{"varchar(20)", "literal", "it's", "'it''s'"},
		{"varchar(20)", "literal", `a\b`, `'a\\b'`},
		{"varchar(20)", "literal", "42", "'42'"},
		{"int", "literal", "0", "0"},
		{"decimal(10,2)", "literal", "1.50", "1.50"},
		{"bit(1)", "literal", "b'1'", "b'1'"},
		{"timestamp", "literal", "CURRENT_TIMESTAMP", "CURRENT_TIMESTAMP"},
		{"datetime(3)", "expression", "CURRENT_TIMESTAMP(3)", "CURRENT_TIMESTAMP(3)"},
		{"char(36)", "expression", "uuid()", "(uuid())"},
		{"text", "expression", `_utf8mb4\'a\'`, "(_utf8mb4'a')"},
		{"json", "expression", "json_array()", "(json_array())"},
		{"varchar(40)", "literal", "CURRENT_TIMESTAMP", "'CURRENT_TIMESTAMP'"},
		{"varchar(10)", "literal", "b'1'", "'b''1'''"},
		{"varchar(20)", "sql", "'pending'", "'pending'"},
		{"char(36)", "sql", "uuid()", "uuid()"},
		{"text", "sql", "'a'", "('a')"},
		// Snapshots from before v2.2.0 have no kind.
		{"varchar(20)", "", "'pending'", "'pending'"},
		{"text", "", "'a'", "('a')"},
		{"varchar(20)", "", "pending", "'pending'"},
		{"varchar(20)", "", "NULL", "NULL"},
		{"int", "", "0", "0"},
		{"timestamp", "", "CURRENT_TIMESTAMP", "CURRENT_TIMESTAMP"},
		{"timestamp", "", "current_timestamp()", "current_timestamp()"},
		{"char(36)", "", "uuid()", "(uuid())"},
	}
	for _, tc := range cases {
		raw := tc.raw
		c := &ColumnSnapshot{Name: "c", Type: tc.typ, Default: &raw, DefaultKind: tc.kind}
		if got := mysqlDefault(c); got != tc.want {
			t.Errorf("mysqlDefault(%s %s %q) = %s, want %s", tc.typ, tc.kind, tc.raw, got, tc.want)
		}
	}
}

func TestGenerateMigrationMySQLNullabilityQuotesLiteralDefault(t *testing.T) {
	d := "pending"
	col := func(nullable bool) []ColumnSnapshot {
		return []ColumnSnapshot{{Name: "status", Type: "varchar(20)", Nullable: nullable, Default: &d, DefaultKind: "literal"}}
	}
	before := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{{ID: "db.t", Name: "t", Columns: col(false)}}}
	after := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{{ID: "db.t", Name: "t", Columns: col(true)}}}
	stmts := GenerateMigration(CompareSnapshots(before, after), DialectMySQL).Statements
	if !slices.Contains(stmts, "ALTER TABLE `db`.`t` MODIFY COLUMN `status` varchar(20) DEFAULT 'pending';") {
		t.Fatalf("mysql nullability change:\n%s", strings.Join(stmts, "\n"))
	}
}

// A name with a line break must not end a review comment and run as SQL.
func TestGenerateMigrationCommentLinesStayComments(t *testing.T) {
	name := "label\nSELECT 1; --"
	cr := "x\rDROP TABLE t; --"
	before := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{
		{ID: "main.t", Name: "t", Columns: []ColumnSnapshot{{Name: name, Type: "TEXT"}, {Name: cr, Type: "TEXT"}}},
	}}
	after := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{
		{ID: "main.t", Name: "t", Columns: []ColumnSnapshot{{Name: name, Type: "INTEGER"}, {Name: cr, Type: "INTEGER"}}},
	}}
	// ClickHouse writes a comment for an added index, so the name goes there.
	chBefore := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{
		{ID: "db.t", Name: "t", Schema: "db", Columns: []ColumnSnapshot{{Name: name, Type: "String"}}},
	}}
	chAfter := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{
		{
			ID: "db.t", Name: "t", Schema: "db", Columns: []ColumnSnapshot{{Name: name, Type: "String"}},
			Indexes: []IndexSnapshot{{Name: name, Columns: []string{name}}},
		},
	}}
	cases := []struct {
		dialect       string
		before, after *SnapshotRecord
	}{
		{DialectSQLite, before, after},
		{DialectClickHouse, chBefore, chAfter},
	}
	for _, tc := range cases {
		stmts := GenerateMigration(CompareSnapshots(tc.before, tc.after), tc.dialect).Statements
		commented := false
		for _, st := range stmts {
			if !strings.HasPrefix(st, "--") || !strings.Contains(st, "SELECT 1") {
				continue
			}
			commented = true
			for _, line := range strings.FieldsFunc(st, func(r rune) bool { return r == '\n' || r == '\r' }) {
				if !strings.HasPrefix(line, "--") {
					t.Fatalf("%s: comment line runs as SQL: %q in\n%s", tc.dialect, line, strings.Join(stmts, "\n"))
				}
			}
		}
		if !commented {
			t.Fatalf("%s: no review comment carries the name:\n%s", tc.dialect, strings.Join(stmts, "\n"))
		}
	}
	if !strings.Contains(strings.Join(GenerateMigration(CompareSnapshots(before, after), DialectSQLite).Statements, "\n"), "-- SELECT 1; --") {
		t.Fatal("the name's second line was dropped instead of commented out")
	}
}

func TestGenerateMigrationOracleBareNumberIsReviewed(t *testing.T) {
	before := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{
		{ID: "APP.T", Name: "T", Columns: []ColumnSnapshot{{Name: "AMOUNT", Type: "NUMBER(12,0)", Nullable: true}}},
	}}
	after := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{
		{ID: "APP.T", Name: "T", Columns: []ColumnSnapshot{{Name: "AMOUNT", Type: "NUMBER", Nullable: true}}},
	}}
	stmts := GenerateMigration(CompareSnapshots(before, after), DialectOracle).Statements
	reviewed := false
	for _, st := range stmts {
		if !strings.Contains(st, "MODIFY") {
			continue
		}
		if !strings.HasPrefix(st, "--") {
			t.Fatalf("bare NUMBER modify runs unreviewed:\n%s", strings.Join(stmts, "\n"))
		}
		reviewed = strings.Contains(st, "AMOUNT")
	}
	if !reviewed {
		t.Fatalf("the NUMBER change is missing from the migration:\n%s", strings.Join(stmts, "\n"))
	}
	if !incompleteType(DialectOracle, "NUMBER") || incompleteType(DialectOracle, "NUMBER(10,2)") {
		t.Fatal("bare NUMBER must be incomplete and NUMBER(p,s) complete")
	}
}

func TestGenerateMigrationClickHouseChangedIndexNotDropped(t *testing.T) {
	cols := []ColumnSnapshot{{Name: "a", Type: "String"}, {Name: "b", Type: "String"}}
	before := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{
		{ID: "db.t", Name: "t", Columns: cols, Indexes: []IndexSnapshot{{Name: "idx", Columns: []string{"a"}}}},
	}}
	after := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{
		{ID: "db.t", Name: "t", Columns: cols, Indexes: []IndexSnapshot{{Name: "idx", Columns: []string{"a", "b"}}}},
	}}
	stmts := GenerateMigration(CompareSnapshots(before, after), DialectClickHouse).Statements
	joined := strings.Join(stmts, "\n")
	if !strings.Contains(joined, "DROP INDEX") {
		t.Fatalf("expected the drop as a review comment:\n%s", joined)
	}
	for _, line := range strings.Split(joined, "\n") {
		if strings.Contains(line, "DROP INDEX") && !strings.HasPrefix(line, "--") {
			t.Fatalf("clickhouse index drop runs while its re-create is manual:\n%s", joined)
		}
	}
}

func TestQuoteIdentEscaping(t *testing.T) {
	cases := map[string]string{
		DialectPostgres:  `"a""b"`,
		DialectMySQL:     "`a\"b`",
		DialectSQLServer: `[a"b]`,
	}
	for d, want := range cases {
		if got := quoteIdent(d, `a"b`); got != want {
			t.Errorf("%s: got %s want %s", d, got, want)
		}
	}
	if got := quoteIdent(DialectSQLServer, "a]b"); got != "[a]]b]" {
		t.Errorf("sqlserver bracket escape: %s", got)
	}
	if got := quoteIdent(DialectMySQL, "a`b"); got != "`a``b`" {
		t.Errorf("mysql backtick escape: %s", got)
	}
}

// SQL Server and Oracle snapshots keep the bare type name. DDL built from it
// would shrink or reject the column, so it is left as a comment to review.
func TestGenerateMigrationCommentsOutTypesWithoutLength(t *testing.T) {
	before := &SnapshotRecord{ID: "a", CapturedAt: "t1", Tables: []TableSnapshot{{
		ID: "app.users", Name: "users", Schema: "app",
		Columns: []ColumnSnapshot{{Name: "id", Type: "int"}, {Name: "name", Type: "int"}},
	}}}
	after := &SnapshotRecord{ID: "b", CapturedAt: "t2", Tables: []TableSnapshot{
		{
			ID: "app.users", Name: "users", Schema: "app",
			Columns: []ColumnSnapshot{{Name: "id", Type: "int"}, {Name: "name", Type: "nvarchar"}, {Name: "note", Type: "varchar2"}},
		},
		{ID: "app.tags", Name: "tags", Schema: "app", Columns: []ColumnSnapshot{{Name: "label", Type: "VARCHAR2"}}},
	}}
	diff := CompareSnapshots(before, after)
	for dialect, runnable := range map[string][]string{
		DialectSQLServer: {"ALTER TABLE [app].[users] ALTER COLUMN [name] nvarchar"},
		DialectOracle:    {`ALTER TABLE "app"."users" ADD ("note" varchar2 NOT NULL)`, `CREATE TABLE "app"."tags"`},
	} {
		sql := strings.Join(GenerateMigration(diff, dialect).Statements, "\n")
		for _, stmt := range runnable {
			if strings.Contains(sql, "\n"+stmt) {
				t.Errorf("%s: %q is runnable:\n%s", dialect, stmt, sql)
			}
			if !strings.Contains(sql, "-- "+stmt) {
				t.Errorf("%s: %q not kept as a comment:\n%s", dialect, stmt, sql)
			}
		}
		if !strings.Contains(sql, "-- Review: the snapshot has no length or precision") {
			t.Errorf("%s: missing review note:\n%s", dialect, sql)
		}
	}
}
