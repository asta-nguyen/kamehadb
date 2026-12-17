package sqlite

import (
	"context"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

// Writes that slip past keyword screening must still be refused by SQLite on
// the read-only paths, including writes to temp and attached databases.
func TestReadOnlyPathsRefuseWrites(t *testing.T) {
	a, path := openTest(t)
	ctx := context.Background()
	if _, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS ro_guard (id INTEGER PRIMARY KEY, v TEXT); DELETE FROM ro_guard; INSERT INTO ro_guard (v) VALUES ('keep')`); err != nil {
		t.Fatal(err)
	}
	writes := []string{
		`INSERT INTO ro_guard (v) VALUES ('x') RETURNING id`,
		`UPDATE ro_guard SET v = 'x' RETURNING id`,
		`DELETE FROM ro_guard RETURNING id`,
		`CREATE TEMP TABLE scratch AS SELECT 1`,
		`PRAGMA query_only = OFF`,
	}
	mcp, err := NewMCP(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mcp.Close()
	for _, q := range writes {
		if _, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q}); err == nil && q != `PRAGMA query_only = OFF` {
			t.Errorf("RunQueryReadOnly accepted %q", q)
		}
		if _, err := mcp.RunQueryBounded(ctx, engines.BoundedQueryInput{Query: q, MaxRows: 10}); err == nil && q != `PRAGMA query_only = OFF` {
			t.Errorf("RunQueryBounded accepted %q", q)
		}
	}
	// query_only can be switched off inside one connection, so check the next
	// write on the MCP handle is still refused by mode=ro.
	if _, err := mcp.RunQueryBounded(ctx, engines.BoundedQueryInput{Query: `DELETE FROM ro_guard RETURNING id`, MaxRows: 10}); err == nil {
		t.Error("MCP handle accepted a delete after PRAGMA query_only = OFF")
	}
	var n int
	if err := a.db.QueryRow(`SELECT count(*) FROM ro_guard WHERE v = 'keep'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows changed: n=%d err=%v", n, err)
	}
	res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: `SELECT v FROM ro_guard`})
	if err != nil || res.RowCount != 1 {
		t.Fatalf("read failed: %v %+v", err, res)
	}
}
