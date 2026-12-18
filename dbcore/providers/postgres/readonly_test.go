package postgres

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Writes that keyword screening cannot see (setval, a function that writes, a
// chain that ends the transaction) must be refused by PostgreSQL itself on the
// read-only GUI path and the MCP path.
func TestPostgresReadOnlyPathsRefuseWrites(t *testing.T) {
	dsn := os.Getenv("KAMEHADB_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set KAMEHADB_TEST_POSTGRES for private fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), previewTestTimeout)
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
	// Registered before the schema drop, so the drop runs first.
	t.Cleanup(pool.Close)
	// Temp objects are writable even in a READ ONLY transaction, so the
	// fixture uses a short-lived real schema and drops it afterwards.
	schema := fmt.Sprintf("kamehadb_ro_test_%d", time.Now().UnixNano())
	setup := fmt.Sprintf(`CREATE SCHEMA %[1]s;
		CREATE TABLE %[1]s.ro_guard (id int);
		CREATE SEQUENCE %[1]s.ro_guard_seq;
		CREATE FUNCTION %[1]s.ro_guard_write() RETURNS int LANGUAGE sql AS 'INSERT INTO %[1]s.ro_guard VALUES (1) RETURNING id';`, schema)
	if _, err := pool.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	})
	for _, timeout := range []int64{0, 30000} {
		a := &Adapter{pool: pool, timeoutMs: timeout}
		res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: `SELECT current_setting('transaction_read_only') AS ro`})
		if err != nil || len(res.Rows) != 1 || res.Value(0, "ro") != "on" {
			t.Fatalf("timeout %d: read-only setting: %v %+v", timeout, err, res)
		}
		writes := []string{
			"SELECT setval('" + schema + ".ro_guard_seq', 42)",
			"SELECT " + schema + ".ro_guard_write()",
			"SELECT 1; COMMIT; DELETE FROM " + schema + ".ro_guard",
			"WITH gone AS (DELETE FROM " + schema + ".ro_guard RETURNING id) SELECT * FROM gone",
		}
		for _, q := range writes {
			if _, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q}); err == nil {
				t.Errorf("timeout %d: RunQueryReadOnly accepted %q", timeout, q)
			}
			if _, err := a.RunQueryBounded(ctx, engines.BoundedQueryInput{Query: q, MaxRows: 10}); err == nil {
				t.Errorf("timeout %d: RunQueryBounded accepted %q", timeout, q)
			}
		}
	}
	var last int64
	if err := pool.QueryRow(ctx, "SELECT last_value FROM "+schema+".ro_guard_seq").Scan(&last); err != nil || last == 42 {
		t.Fatalf("sequence moved: %d %v", last, err)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+schema+".ro_guard").Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows written: %d %v", n, err)
	}
}
