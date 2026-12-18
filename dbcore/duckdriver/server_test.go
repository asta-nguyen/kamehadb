package duckdriver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

// readOnlyTestAdapter records which path ran, so dispatch can be checked to
// route queryReadOnly to RunQueryReadOnly and never to RunQuery.
type readOnlyTestAdapter struct {
	engines.UnsupportedAdapter
	plain, readOnly int
}

func (a *readOnlyTestAdapter) RunQuery(context.Context, engines.RunQueryInput) (*engines.QueryResult, error) {
	a.plain++
	return &engines.QueryResult{}, nil
}

func (a *readOnlyTestAdapter) RunQueryReadOnly(context.Context, engines.RunQueryInput) (*engines.QueryResult, error) {
	a.readOnly++
	return &engines.QueryResult{}, nil
}

type plainOnlyTestAdapter struct {
	engines.UnsupportedAdapter
	plain int
}

func (a *plainOnlyTestAdapter) RunQuery(context.Context, engines.RunQueryInput) (*engines.QueryResult, error) {
	a.plain++
	return &engines.QueryResult{}, nil
}

func TestDispatchQueryReadOnlyNeverFallsBackToRunQuery(t *testing.T) {
	params, err := json.Marshal(engines.RunQueryInput{Query: "SELECT 1"})
	if err != nil {
		t.Fatal(err)
	}
	request := Request{ID: 1, Method: MethodQueryReadOnly, Params: params}
	capable := &readOnlyTestAdapter{}
	if _, err := dispatch(context.Background(), capable, request); err != nil || capable.readOnly != 1 || capable.plain != 0 {
		t.Fatalf("read-only dispatch = %v, readOnly=%d plain=%d", err, capable.readOnly, capable.plain)
	}
	plain := &plainOnlyTestAdapter{}
	if _, err := dispatch(context.Background(), plain, request); err == nil || plain.plain != 0 {
		t.Fatalf("adapter without read-only support = %v, plain=%d; want a refusal without running SQL", err, plain.plain)
	}
}
