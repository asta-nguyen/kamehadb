package sqlite

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/dbcore/sqlsafety"
)

// Use an independent read-only connection so export cancellation cannot cancel
// the grid or inherit a writing transaction. query_only also protects temp and
// attached databases; screening rejects ATTACH/PRAGMA/statement chains.
func (a *Adapter) ExportQueryCSV(ctx context.Context, input engines.RunQueryInput, output io.Writer) (*engines.QueryExportStats, error) {
	if safe, reason := sqlsafety.Check(input.Query); !safe {
		return nil, errors.New(reason)
	}
	if strings.TrimSpace(input.Query) == "" {
		return nil, errors.New("A read-only query is required for export")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	db, err := openReadOnly(a.path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, input.Query, input.Params...)
	if err != nil {
		return nil, err
	}
	defer func() { cancel(); rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	writer, err := engines.NewCSVExporter(output, columns)
	if err != nil {
		return nil, err
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		if err := writer.WriteRow(ctx, values); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return writer.Finish(ctx)
}
