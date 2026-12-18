package clickhouse

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

const readOnlyDatabase = "kamehadb_test_readonly"

// ClickHouse itself must refuse writes on the read-only path, including a
// query that tries to lift readonly, while reads and SETTINGS clauses keep
// working. Accounts whose profile already sets readonly must still read.
func TestPrivateNativeClickHouseReadOnly(t *testing.T) {
	db, port := privateHTTPDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), privateHTTPTimeout)
	defer cancel()
	if _, err := db.ExecContext(ctx, "CREATE DATABASE "+readOnlyDatabase); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP DATABASE "+readOnlyDatabase) })
	for _, query := range []string{
		"CREATE TABLE " + readOnlyDatabase + ".guard(id UInt64) ENGINE=MergeTree ORDER BY id",
		"INSERT INTO " + readOnlyDatabase + ".guard VALUES (1)",
	} {
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	profiles := map[string]string{defaultUser: "fixture-only"}
	// A readonly=1 profile cannot connect through clickhouse-go at all (its
	// hello query sets max_execution_time), so only readonly=2 is exercised.
	const profileUser = "kamehadb_test_ro2"
	if _, err := db.ExecContext(ctx, "CREATE USER "+profileUser+" IDENTIFIED BY 'fixture-only' SETTINGS readonly=2"); err != nil {
		t.Logf("skipping the readonly profile account: %v", err)
	} else {
		t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP USER "+profileUser) })
		if _, err := db.ExecContext(ctx, "GRANT SELECT ON "+readOnlyDatabase+".* TO "+profileUser); err != nil {
			t.Fatal(err)
		}
		profiles[profileUser] = "fixture-only"
	}
	for user, password := range profiles {
		t.Run(user, func(t *testing.T) {
			a, err := New(engines.ConnProfile{Kind: engines.KindClickHouse, Host: "127.0.0.1", Port: port, Username: user, Password: password, Database: readOnlyDatabase})
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			for _, q := range []string{"SELECT id FROM guard", "SELECT id FROM guard SETTINGS max_threads = 1"} {
				res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q})
				if err != nil || res.RowCount != 1 || len(res.Columns) != 1 || res.Columns[0].Name != "id" {
					t.Fatalf("%q on the read-only path = %+v, %v", q, res, err)
				}
			}
			res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: fmt.Sprintf("SELECT number FROM numbers(%d)", engines.MaxGuiRows+1)})
			if err != nil || !res.Truncated || res.RowCount != engines.MaxGuiRows {
				t.Fatalf("truncated read on the read-only path = %v rows truncated=%v, %v", res.RowCount, res.Truncated, err)
			}
			for _, q := range []string{
				"INSERT INTO guard VALUES (2)",
				"INSERT INTO guard SETTINGS readonly = 0 VALUES (2)",
				"CREATE TABLE created(id UInt64) ENGINE=Memory",
				"ALTER TABLE guard DELETE WHERE 1",
				"TRUNCATE TABLE guard",
				"SELECT id FROM guard SETTINGS readonly = 0",
			} {
				_, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q})
				if err == nil || !strings.Contains(err.Error(), "readonly") {
					t.Errorf("%q on the read-only path = %v, want a readonly refusal", q, err)
				}
			}
		})
	}
	var n uint64
	if err := db.QueryRowContext(ctx, "SELECT count() FROM "+readOnlyDatabase+".guard").Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows changed: %d %v", n, err)
	}
	var tables uint64
	if err := db.QueryRowContext(ctx, "SELECT count() FROM system.tables WHERE database = '"+readOnlyDatabase+"'").Scan(&tables); err != nil || tables != 1 {
		t.Fatalf("tables created: %d %v", tables, err)
	}
}
