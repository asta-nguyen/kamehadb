package sqlserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

const readOnlyTestTimeout = 30 * time.Second

// privateAdapter opens the opt-in SQL Server fixture named by
// KAMEHADB_TEST_SQLSERVER (sqlserver://user:pass@host:port?database=name).
func privateAdapter(t *testing.T) *Adapter {
	t.Helper()
	raw := os.Getenv("KAMEHADB_TEST_SQLSERVER")
	if raw == "" {
		t.Skip("set KAMEHADB_TEST_SQLSERVER for a private SQL Server fixture")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseInt(portText, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := u.User.Password()
	a, err := New(engines.ConnProfile{Kind: engines.KindSQLServer, Host: host, Port: port, Database: u.Query().Get("database"), Username: u.User.Username(), Password: password})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// SQL Server has no read-only transaction, so the read-only path rolls every
// query back. Writes the keyword screening cannot see (dynamic SQL in EXEC)
// must therefore leave the table as it was, while reads still return rows.
func TestSQLServerReadOnlyRollsBackWrites(t *testing.T) {
	a := privateAdapter(t)
	ctx, cancel := context.WithTimeout(context.Background(), readOnlyTestTimeout)
	defer cancel()
	table := fmt.Sprintf("kamehadb_ro_guard_%d", time.Now().UnixNano())
	created := table + "_created"
	if _, err := a.db.ExecContext(ctx, "CREATE TABLE "+table+" (id INT); INSERT INTO "+table+" VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = a.db.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table+"; DROP TABLE IF EXISTS "+created)
	})
	res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: "SELECT id FROM " + table})
	if err != nil || res.RowCount != 1 || len(res.Columns) != 1 || res.Columns[0].Name != "id" {
		t.Fatalf("read on the read-only path = %+v, %v", res, err)
	}
	// Truncation cancels the streaming query; the transaction must survive it
	// so the result keeps RunQuery's shape instead of failing the probe.
	res, err = a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: fmt.Sprintf("SELECT TOP %d a.object_id FROM sys.all_objects a CROSS JOIN sys.all_objects b", engines.MaxGuiRows+1)})
	if err != nil || !res.Truncated || res.RowCount != engines.MaxGuiRows {
		t.Fatalf("truncated read on the read-only path = %v rows truncated=%v, %v", res.RowCount, res.Truncated, err)
	}
	for _, q := range []string{
		"INSERT INTO " + table + " VALUES (2)",
		"UPDATE " + table + " SET id = 3",
		"SELECT 1 AS one EXEC('DELETE FROM " + table + "')",
		"CREATE TABLE " + created + " (id INT)",
	} {
		if _, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q}); err != nil {
			t.Logf("%q: %v", q, err)
		}
		var ids []int
		rows, err := a.db.QueryContext(ctx, "SELECT id FROM "+table)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		rows.Close()
		if len(ids) != 1 || ids[0] != 1 {
			t.Fatalf("%q changed the table: %v", q, ids)
		}
		var exists int
		if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys.tables WHERE name = @p1", created).Scan(&exists); err != nil || exists != 0 {
			t.Fatalf("%q created a table: %d %v", q, exists, err)
		}
	}
	// A batch that ends the transaction itself is the documented gap: the
	// write after COMMIT is kept, but it must be reported, not a success.
	_, err = a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: "SELECT 1 AS one COMMIT EXEC('DELETE FROM " + table + "')"})
	if !errors.Is(err, errReadOnlyTransactionEnded) {
		t.Fatalf("a batch that committed the read-only transaction = %v, want errReadOnlyTransactionEnded", err)
	}
	res, err = a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: "SELECT @@TRANCOUNT AS open_transactions"})
	if err != nil || res.RowCount != 1 {
		t.Fatalf("pool unusable after a committed batch: %+v %v", res, err)
	}
	res, err = a.RunQuery(ctx, engines.RunQueryInput{Query: "SELECT @@TRANCOUNT AS open_transactions"})
	if err != nil || res.RowCount != 1 || fmt.Sprint(res.Value(0, "open_transactions")) != "0" {
		t.Fatalf("plain path inherited a transaction: %+v %v", res, err)
	}
}
