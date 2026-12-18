package sqlite

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"runtime"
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

// The read-only handle must open relative paths and names with URI
// characters, which a file:// URL would misread as a host or a query.
func TestReadOnlyOpensUnusualPaths(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, name := range []string{"rel.db", "with space #1 %20.db"} {
		db, err := sql.Open("sqlite", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("CREATE TABLE t (v INTEGER); INSERT INTO t VALUES (7)"); err != nil {
			t.Fatal(err)
		}
		db.Close()
		a, err := NewMCP(name)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		res, err := a.RunQueryBounded(context.Background(), engines.BoundedQueryInput{Query: "SELECT v FROM t", MaxRows: 1})
		a.Close()
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("%q: read failed: %v", name, err)
		}
	}
}

func TestURIPath(t *testing.T) {
	for _, tc := range []struct{ goos, in, want string }{
		{"linux", "/abs/x.db", "/abs/x.db"},
		{"linux", "rel/x.db", "rel/x.db"},
		{"linux", "a:b.db", "a:b.db"},
		{"darwin", "C:/Users/x.db", "C:/Users/x.db"},
		{"linux", "/a#b?c%d.db", "/a%23b%3Fc%25d.db"},
		{"windows", "C:/Users/x.db", "/C:/Users/x.db"},
		{"windows", `C:\Users\x.db`, "/C:/Users/x.db"},
		{"windows", "rel/x.db", "rel/x.db"},
		{"windows", "C:foo.db", "C:foo.db"},
	} {
		if got := uriPathFor(tc.goos, tc.in); got != tc.want {
			t.Errorf("uriPathFor(%q, %q) = %q, want %q", tc.goos, tc.in, got, tc.want)
		}
	}
}

// A relative POSIX name with a colon must open the same file read-only that
// the read-write handle opened.
func TestRelativePathWithColonOpensReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("colons are not allowed in Windows file names")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	db, err := sql.Open("sqlite", "file:a:b.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE t (v INTEGER); INSERT INTO t VALUES (7)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	a, err := NewMCP("a:b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	res, err := a.RunQueryBounded(context.Background(), engines.BoundedQueryInput{Query: "SELECT v FROM t", MaxRows: 1})
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("read failed: %v", err)
	}
}

func TestClampEstimateDoesNotWrap(t *testing.T) {
	if got := clampEstimate(math.Exp2(63)); got != math.MaxInt64 {
		t.Fatalf("clampEstimate(2^63) = %d, want MaxInt64", got)
	}
	if got := clampEstimate(1234); got != 1234 {
		t.Fatalf("clampEstimate(1234) = %d", got)
	}
}
