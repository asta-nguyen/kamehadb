package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

const (
	// metadataWhileBusyLimit is far below the long query's runtime, so a
	// metadata call that waited for the query's connection fails the test.
	metadataWhileBusyLimit = time.Second
	longQueryStartDelay    = 100 * time.Millisecond
	longQueryTimeout       = 20 * time.Second
	// The recursive CTE runs until cancelled: far more rows than SQLite can
	// count within longQueryTimeout.
	longQuery = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT count(*) AS n FROM c"
)

// A long RunQuery must not block schema browsing on a file database: the
// session connection runs user SQL while metadata reads use their own pool.
func TestLongQueryDoesNotBlockMetadata(t *testing.T) {
	a, _ := openTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), longQueryTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := a.RunQuery(ctx, engines.RunQueryInput{Query: longQuery})
		done <- err
	}()
	time.Sleep(longQueryStartDelay)
	start := time.Now()
	tables, err := a.ListTables(context.Background(), nil)
	elapsed := time.Since(start)
	t.Logf("ListTables during a long query took %s", elapsed)
	if err != nil || len(tables) != 2 {
		t.Fatalf("ListTables = %+v, %v", tables, err)
	}
	select {
	case err := <-done:
		t.Fatalf("long query ended before ListTables was measured: %v", err)
	default:
	}
	if elapsed > metadataWhileBusyLimit {
		t.Fatalf("ListTables waited %s for the busy connection", elapsed)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled long query succeeded")
	}
}

// User SQL keeps one session connection, so a transaction, a TEMP table and
// the metadata pool's view of committed data behave as with one connection.
func TestSessionStateSpansRunQueryCalls(t *testing.T) {
	a, _ := openTest(t)
	ctx := context.Background()
	for _, q := range []string{
		"BEGIN",
		"INSERT INTO teams (title) VALUES ('c')",
		"CREATE TEMP TABLE scratch (x INTEGER)",
		"INSERT INTO scratch VALUES (1)",
	} {
		if _, err := a.RunQuery(ctx, engines.RunQueryInput{Query: q}); err != nil {
			t.Fatalf("%q: %v", q, err)
		}
	}
	if tables, err := a.ListTables(ctx, nil); err != nil || len(tables) != 2 {
		t.Fatalf("ListTables inside an open session transaction = %+v, %v", tables, err)
	}
	res, err := a.RunQuery(ctx, engines.RunQueryInput{Query: "SELECT count(*) AS n FROM scratch"})
	if err != nil || res.Value(0, "n") != int64(1) {
		t.Fatalf("TEMP table lost between calls: %+v %v", res, err)
	}
	if _, err := a.RunQuery(ctx, engines.RunQueryInput{Query: "COMMIT"}); err != nil {
		t.Fatalf("COMMIT on the session: %v", err)
	}
	page, err := a.PreviewRows(ctx, engines.PreviewRowsInput{TableID: "teams"})
	if err != nil || page.RowCount != 3 {
		t.Fatalf("committed row not visible to the pool: %+v %v", page, err)
	}
}

// Every pooled connection must carry the DSN pragmas, not only the first.
func TestPooledConnectionsShareSettings(t *testing.T) {
	a, _ := openTest(t)
	ctx := context.Background()
	first, err := a.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := a.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for _, conn := range []*sql.Conn{first, second} {
		for name, want := range map[string]int64{"busy_timeout": sqliteBusyTimeout.Milliseconds(), "cache_size": -sqlitePageCacheKiB, "temp_store": 1} {
			var got int64
			if err := conn.QueryRowContext(ctx, "PRAGMA "+name).Scan(&got); err != nil || got != want {
				t.Fatalf("%s: got %d (%v), want %d", name, got, err, want)
			}
		}
	}
}

// An in-memory database exists once per connection, so metadata must read
// the same connection that ran the user's SQL.
func TestMemoryDatabaseUsesOneConnection(t *testing.T) {
	a, err := New(engines.ConnProfile{Kind: engines.KindSQLite, FilePath: sqliteMemoryPath})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	if _, err := a.RunQuery(ctx, engines.RunQueryInput{Query: "CREATE TABLE notes (id INTEGER)"}); err != nil {
		t.Fatal(err)
	}
	if tables, err := a.ListTables(ctx, nil); err != nil || len(tables) != 1 {
		t.Fatalf("in-memory table not visible to metadata: %+v %v", tables, err)
	}
}

// New now opens a file: URI so pragmas travel in the DSN; relative paths and
// names with URI characters must still reach the same file.
func TestNewOpensUnusualPaths(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, name := range []string{"rel.db", "with space #1 %20.db"} {
		db, err := sql.Open("sqlite", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("CREATE TABLE t (v INTEGER)"); err != nil {
			t.Fatal(err)
		}
		db.Close()
		a, err := New(engines.ConnProfile{Kind: engines.KindSQLite, FilePath: name})
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		tables, err := a.ListTables(context.Background(), nil)
		a.Close()
		if err != nil || len(tables) != 1 {
			t.Fatalf("%q: opened another file: %+v %v", name, tables, err)
		}
	}
}
