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
	if !slices.Contains(stmts, "ALTER TABLE `db`.`t` ALTER COLUMN `c` SET DEFAULT 'a';") || strings.Contains(joined, "MODIFY") {
		t.Fatalf("mysql default-only change:\n%s", joined)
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
