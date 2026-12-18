package oracle

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

const (
	readOnlyTestTimeout = 60 * time.Second
	tableSettleDelay    = 5 * time.Second
)

// privateAdapter opens the opt-in Oracle fixture named by
// KAMEHADB_TEST_ORACLE (oracle://user:pass@host:port/service).
func privateAdapter(t *testing.T) *Adapter {
	t.Helper()
	raw := os.Getenv("KAMEHADB_TEST_ORACLE")
	if raw == "" {
		t.Skip("set KAMEHADB_TEST_ORACLE for a private Oracle fixture")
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
	a, err := New(engines.ConnProfile{Kind: engines.KindOracle, Host: host, Port: port, Database: strings.TrimPrefix(u.Path, "/"), Username: u.User.Username(), Password: password})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// Oracle itself must refuse DML on the read-only path (ORA-01456), including
// DML the keyword screening cannot see, while reads keep RunQuery's shape.
func TestOracleReadOnlyRefusesWrites(t *testing.T) {
	a := privateAdapter(t)
	ctx, cancel := context.WithTimeout(context.Background(), readOnlyTestTimeout)
	defer cancel()
	table := fmt.Sprintf("KAMEHADB_RO_%d", time.Now().UnixNano()%1_000_000_000)
	if _, err := a.db.ExecContext(ctx, "CREATE TABLE "+table+" (id NUMBER)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = a.db.ExecContext(context.Background(), "DROP TABLE "+table+" PURGE") })
	if _, err := a.db.ExecContext(ctx, "INSERT INTO "+table+" VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	// A read-only transaction reads at its start SCN, and Oracle refuses
	// (ORA-01466) a table whose definition is newer than that snapshot's
	// time granularity, so the fixture lets the new table settle first.
	time.Sleep(tableSettleDelay)
	res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: "SELECT id FROM " + table})
	if err != nil || res.RowCount != 1 || len(res.Columns) != 1 || res.Columns[0].Name != "ID" {
		t.Fatalf("read on the read-only path = %+v, %v", res, err)
	}
	res, err = a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: fmt.Sprintf("SELECT level AS n FROM dual CONNECT BY level <= %d", engines.MaxGuiRows+1)})
	if err != nil || !res.Truncated || res.RowCount != engines.MaxGuiRows {
		t.Fatalf("truncated read on the read-only path = %v rows truncated=%v, %v", res.RowCount, res.Truncated, err)
	}
	for _, q := range []string{
		"INSERT INTO " + table + " VALUES (2)",
		"UPDATE " + table + " SET id = 3",
		"DELETE FROM " + table,
		"BEGIN EXECUTE IMMEDIATE 'DELETE FROM " + table + "'; END;",
	} {
		_, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q})
		if err == nil || !strings.Contains(err.Error(), "ORA-01456") {
			t.Errorf("%q on the read-only path = %v, want ORA-01456", q, err)
		}
	}
	var n int
	if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE id = 1").Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows changed: %d %v", n, err)
	}
	if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows added: %d %v", n, err)
	}
	// The pooled connection must leave the read-only transaction behind.
	if _, err := a.RunQuery(ctx, engines.RunQueryInput{Query: "INSERT INTO " + table + " VALUES (4)"}); err != nil {
		t.Fatalf("plain path inherited the read-only transaction: %v", err)
	}
}
