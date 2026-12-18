package embedded

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

const readOnlyCancelAfter = 50 * time.Millisecond

// DuckDB itself must refuse writes to the database file on the read-only
// path while reads keep RunQuery's shape and budget, and the single pooled
// connection must leave the read-only transaction behind, even when the
// request is cancelled mid-query.
func TestRunQueryReadOnlyRefusesWrites(t *testing.T) {
	a, err := New(testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: "SELECT id, name FROM users ORDER BY id"})
	if err != nil || res.RowCount != 3 || len(res.Columns) != 2 || res.Columns[1].Name != "name" {
		t.Fatalf("read on the read-only path = %+v, %v", res, err)
	}
	res, err = a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: fmt.Sprintf("SELECT * FROM range(%d)", engines.MaxGuiRows+1)})
	if err != nil || !res.Truncated || res.RowCount != engines.MaxGuiRows {
		t.Fatalf("truncated read on the read-only path = %v rows truncated=%v, %v", res.RowCount, res.Truncated, err)
	}
	for _, q := range []string{
		"INSERT INTO users VALUES (4, 'dave', true)",
		"UPDATE users SET name = 'x'",
		"DELETE FROM users",
		"CREATE TABLE created (id INTEGER)",
		"DROP TABLE orders",
	} {
		_, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q})
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("%q on the read-only path = %v, want a read-only refusal", q, err)
		}
	}
	cancelled, cancel := context.WithTimeout(ctx, readOnlyCancelAfter)
	defer cancel()
	if _, err := a.RunQueryReadOnly(cancelled, engines.RunQueryInput{Query: "SELECT count(*) FROM range(1000000000000)"}); err == nil {
		t.Fatal("cancelled read-only request succeeded")
	}
	res, err = a.RunQuery(ctx, engines.RunQueryInput{Query: "SELECT count(*) AS n FROM users"})
	if err != nil || fmt.Sprint(res.Value(0, "n")) != "3" {
		t.Fatalf("users changed: %+v %v", res, err)
	}
	if _, err := a.RunQuery(ctx, engines.RunQueryInput{Query: "INSERT INTO users VALUES (4, 'dave', true)"}); err != nil {
		t.Fatalf("plain path inherited the read-only transaction: %v", err)
	}
}
