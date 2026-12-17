package api

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

// readOnlyRunnerAdapter records which path ran, so the test can tell whether
// the database-enforced read-only path was used.
type readOnlyRunnerAdapter struct {
	readOnlyPolicyAdapter
	readOnlyCalls int32
}

func (a *readOnlyRunnerAdapter) RunQueryReadOnly(_ context.Context, input engines.RunQueryInput) (*engines.QueryResult, error) {
	atomic.AddInt32(&a.readOnlyCalls, 1)
	a.query = input.Query
	return &engines.QueryResult{}, nil
}

func readOnlyRunnerService(t *testing.T, readOnly bool) (*SqlService, *readOnlyRunnerAdapter) {
	t.Helper()
	adapter := &readOnlyRunnerAdapter{}
	registry := testDB(t, &requestSQLLoader{})
	testRegister(t, registry, requestFixtureKind, func(engines.ConnProfile) (engines.SQLAdapter, error) { return adapter, nil })
	service := NewSqlService(registry, newTTLCache(), func(string) (bool, error) { return readOnly, nil })
	t.Cleanup(func() {
		service.requests.close()
		registry.Close()
	})
	return service, adapter
}

// A read-only connection must reach the engine's read-only path when the
// engine has one; a writable connection keeps the normal path.
func TestRunQueryUsesDatabaseReadOnlyPath(t *testing.T) {
	t.Run("read-only", func(t *testing.T) {
		service, adapter := readOnlyRunnerService(t, true)
		if _, err := service.RunQuery("connection", engines.RunQueryInput{Query: "SELECT 1"}); err != nil {
			t.Fatal(err)
		}
		if atomic.LoadInt32(&adapter.readOnlyCalls) != 1 || atomic.LoadInt32(&adapter.calls) != 0 {
			t.Fatalf("readOnly calls = %d, normal calls = %d", adapter.readOnlyCalls, adapter.calls)
		}
	})
	t.Run("read-only still screens first", func(t *testing.T) {
		service, adapter := readOnlyRunnerService(t, true)
		if _, err := service.RunQuery("connection", engines.RunQueryInput{Query: "DELETE FROM t"}); err == nil {
			t.Fatal("read-only connection accepted a delete")
		}
		if atomic.LoadInt32(&adapter.readOnlyCalls) != 0 || atomic.LoadInt32(&adapter.calls) != 0 {
			t.Fatal("rejected query reached the adapter")
		}
	})
	t.Run("writable", func(t *testing.T) {
		service, adapter := readOnlyRunnerService(t, false)
		if _, err := service.RunQuery("connection", engines.RunQueryInput{Query: "UPDATE t SET x = 1"}); err != nil {
			t.Fatal(err)
		}
		if atomic.LoadInt32(&adapter.readOnlyCalls) != 0 || atomic.LoadInt32(&adapter.calls) != 1 {
			t.Fatalf("readOnly calls = %d, normal calls = %d", adapter.readOnlyCalls, adapter.calls)
		}
	})
}
