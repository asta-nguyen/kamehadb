package postgres

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/jackc/pgx/v5/pgxpool"
)

// informationSchemaCompletionsSQL is the information_schema query that
// GetCompletions ran before it moved to pg_catalog; the test checks that
// both return the same rows.
const informationSchemaCompletionsSQL = `
WITH pk_cols AS (
		SELECT ku.table_schema, ku.table_name, ku.column_name
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage ku
			ON tc.constraint_catalog = ku.constraint_catalog
			AND tc.constraint_schema = ku.constraint_schema
			AND tc.constraint_name = ku.constraint_name
			AND tc.table_schema = ku.table_schema
			AND tc.table_name = ku.table_name
		WHERE tc.constraint_type = 'PRIMARY KEY'
			AND tc.table_schema = $1
	), fk_cols AS (
		SELECT ku.table_schema, ku.table_name, ku.column_name,
			ccu.table_name AS ref_table, ccu.column_name AS ref_column, ccu.table_schema AS ref_table_schema
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage ku
			ON tc.constraint_catalog = ku.constraint_catalog
			AND tc.constraint_schema = ku.constraint_schema
			AND tc.constraint_name = ku.constraint_name
			AND tc.table_schema = ku.table_schema
		JOIN information_schema.constraint_column_usage ccu
			ON tc.constraint_catalog = ccu.constraint_catalog
			AND tc.constraint_schema = ccu.constraint_schema
			AND tc.constraint_name = ccu.constraint_name
		WHERE tc.constraint_type = 'FOREIGN KEY'
			AND tc.table_schema = $1
	)
	SELECT
		c.table_name,
		c.table_schema,
		c.column_name,
		c.data_type,
		c.is_nullable,
		c.column_default,
		CASE WHEN pk.column_name IS NOT NULL THEN true ELSE false END AS primary_key,
		fk.ref_table,
		fk.ref_column,
		fk.ref_table_schema
	FROM information_schema.columns c
	LEFT JOIN pk_cols pk
		ON c.table_schema = pk.table_schema
		AND c.table_name = pk.table_name
		AND c.column_name = pk.column_name
	LEFT JOIN fk_cols fk
		ON c.table_schema = fk.table_schema
		AND c.table_name = fk.table_name
		AND c.column_name = fk.column_name
	WHERE c.table_schema = $1
		AND c.table_name IN (
			SELECT table_name FROM information_schema.tables
			WHERE table_schema = $1 AND table_type = 'BASE TABLE'
		)
	ORDER BY c.table_name, c.ordinal_position
`

// An opt-in fixture compares the catalog queries with the information_schema
// queries they replace. It creates a throwaway schema and drops it afterwards;
// TEMP tables would not do, since information_schema reports them as LOCAL
// TEMPORARY rather than BASE TABLE.
func TestCatalogMatchesInformationSchema(t *testing.T) {
	dsn := os.Getenv("KAMEHADB_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set KAMEHADB_TEST_POSTGRES to a Postgres URL to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	a := &Adapter{pool: pool}
	schema := fmt.Sprintf("kamehadb_catalog_test_%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	// Deferred after pool.Close, so it runs while the pool is still open.
	defer func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop %s: %v", schema, err)
		}
	}()
	if _, err := pool.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE cat_parent (id bigserial PRIMARY KEY, code varchar(20) NOT NULL UNIQUE, price numeric(10,2) DEFAULT 0)`,
		`CREATE TABLE cat_child (
			id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			parent_id bigint REFERENCES cat_parent(id),
			tags text[],
			created_at timestamptz DEFAULT now(),
			doubled int GENERATED ALWAYS AS (id * 2) STORED,
			note text)`,
		`CREATE INDEX cat_child_parent_note_idx ON cat_child (note, parent_id)`,
		`CREATE VIEW cat_view AS SELECT id, note FROM cat_child`,
		`CREATE TABLE cat_pair (a int, b int, PRIMARY KEY (a, b))`,
		`CREATE TABLE cat_pair_ref (id int PRIMARY KEY, pa int, pb int, FOREIGN KEY (pb, pa) REFERENCES cat_pair (b, a))`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	got, err := a.GetCompletions(ctx, &schema)
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.collect(ctx, informationSchemaCompletionsSQL, []any{schema}, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]engines.ColumnInfo{}
	for _, r := range res.rows {
		want[str(r, 0)] = append(want[str(r, 0)], engines.ColumnInfo{
			Name: str(r, 2), Type: str(r, 3), Nullable: str(r, 4) == "YES",
			Default: strP(r, 5), PrimaryKey: boolv(r, 6), ForeignKey: fkRef(r, 7, 8, 9),
		})
	}
	gotTables := map[string]bool{}
	for _, tc := range got {
		gotTables[tc.Name] = true
		if tc.Schema != schema {
			t.Errorf("%s: schema %q", tc.Name, tc.Schema)
		}
		if tc.Name == "cat_pair_ref" {
			// information_schema pairs every column of a composite foreign key
			// with every referenced column (duplicate rows); the catalog query
			// pairs each column with its own.
			byName := map[string]*engines.ColumnForeignKey{}
			for _, c := range tc.Columns {
				byName[c.Name] = c.ForeignKey
			}
			if len(tc.Columns) != 3 || byName["pa"] == nil || byName["pa"].Column != "a" || byName["pb"] == nil || byName["pb"].Column != "b" {
				t.Errorf("composite foreign key columns: %+v", tc.Columns)
			}
			continue
		}
		if !reflect.DeepEqual(tc.Columns, want[tc.Name]) {
			t.Errorf("%s columns\n got %+v\nwant %+v", tc.Name, tc.Columns, want[tc.Name])
		}
	}
	for name := range want {
		if !gotTables[name] {
			t.Errorf("missing table %s", name)
		}
	}
	if gotTables["cat_view"] {
		t.Error("completions list views; information_schema BASE TABLE does not")
	}

	described, err := a.DescribeSchema(ctx, schema)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := a.ListTables(ctx, &schema)
	if err != nil {
		t.Fatal(err)
	}
	if len(described) != len(tables) {
		t.Fatalf("described %d tables, listed %d", len(described), len(tables))
	}
	for i, d := range described {
		if d.Table != tables[i] {
			t.Errorf("table %d: %+v vs %+v", i, d.Table, tables[i])
		}
		indexes, err := a.GetTableIndexes(ctx, d.Table.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(d.Indexes, indexes) {
			t.Errorf("%s indexes\n got %+v\nwant %+v", d.Table.Name, d.Indexes, indexes)
		}
		for _, ix := range d.Indexes {
			// Key order, not table column order: note comes after parent_id
			// in the table but first in the index.
			if ix.Name == "cat_child_parent_note_idx" && !reflect.DeepEqual(ix.Columns, []string{"note", "parent_id"}) {
				t.Errorf("index key order: %v", ix.Columns)
			}
		}
		if d.Table.Name == "cat_pair_ref" {
			continue
		}
		columns, err := a.GetTableColumns(ctx, d.Table.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(d.Columns, columns) {
			t.Errorf("%s columns\n got %+v\nwant %+v", d.Table.Name, d.Columns, columns)
		}
	}
}
