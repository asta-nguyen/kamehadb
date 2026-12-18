package duckdb

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/duckdriver"
	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

// The read-only request must cross the helper boundary as its own method:
// the native helper refuses writes to the file while reads still return.
func TestManagedNativeDuckDBReadOnly(t *testing.T) {
	path := os.Getenv(testDriverEnv)
	if path == "" {
		t.Skip("set " + testDriverEnv + " to an explicitly built native helper")
	}
	root := t.TempDir()
	t.Setenv("KAMEHADB_DATA_DIR", filepath.Join(root, "data"))
	t.Setenv(duckdriver.LocalDriverEnv, path)
	a, err := New(filepath.Join(root, "private.duckdb"), testRuntimeDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(context.Background(), testDriverTimeout)
	defer cancel()
	for _, q := range []string{"CREATE TABLE guard(id BIGINT)", "INSERT INTO guard VALUES (1)"} {
		if _, err := a.RunQuery(ctx, engines.RunQueryInput{Query: q}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: "SELECT id FROM guard"})
	if err != nil || res.RowCount != 1 || len(res.Columns) != 1 {
		t.Fatalf("read on the read-only path = %+v, %v", res, err)
	}
	for _, q := range []string{"INSERT INTO guard VALUES (2)", "CREATE TABLE created(id BIGINT)"} {
		if _, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q}); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("%q on the read-only path = %v, want a read-only refusal", q, err)
		}
	}
	res, err = a.RunQuery(ctx, engines.RunQueryInput{Query: "SELECT count(*) AS n FROM guard"})
	if err != nil || res.Value(0, "n") != json.Number("1") {
		t.Fatalf("rows changed: %+v %v", res, err)
	}
}
