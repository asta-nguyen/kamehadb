package engines

import (
	"encoding/json"
	"io"
)

// rowChunkSize bounds each buffer that holds encoded rows. Fixed chunks avoid
// the repeated copies of one slice growing to the full payload size.
const rowChunkSize = 64 << 10

// rowWriter keeps the JSON of admitted rows and enforces the per-row byte
// allowance. Each Encode call arrives as one Write, so a row never spans two
// chunks and the trailing newline is always at the end of the last chunk.
type rowWriter struct {
	chunks [][]byte
	size   int
	limit  int64
	n      int64
}

type rowMark struct{ chunks, last, size int }

func (w *rowWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.limit-w.n {
		return 0, errResultBudget
	}
	w.appendBytes(p)
	w.n += int64(len(p))
	return len(p), nil
}

func (w *rowWriter) appendBytes(p []byte) {
	if n := len(w.chunks); n > 0 && cap(w.chunks[n-1])-len(w.chunks[n-1]) >= len(p) {
		w.chunks[n-1] = append(w.chunks[n-1], p...)
	} else {
		chunk := make([]byte, 0, max(rowChunkSize, len(p)))
		w.chunks = append(w.chunks, append(chunk, p...))
	}
	w.size += len(p)
}

func (w *rowWriter) mark() rowMark {
	m := rowMark{chunks: len(w.chunks), size: w.size}
	if m.chunks > 0 {
		m.last = len(w.chunks[m.chunks-1])
	}
	return m
}

func (w *rowWriter) reset(m rowMark) {
	w.chunks = w.chunks[:m.chunks]
	if m.chunks > 0 {
		w.chunks[m.chunks-1] = w.chunks[m.chunks-1][:m.last]
	}
	w.size = m.size
}

// json.Encoder ends every value with a newline; the array uses commas.
func (w *rowWriter) trimNewline() {
	last := len(w.chunks) - 1
	w.chunks[last] = w.chunks[last][:len(w.chunks[last])-1]
	w.size--
}

// encodedRows is the JSON array body (without brackets) for exactly rows rows.
type encodedRows struct {
	chunks [][]byte
	size   int
	rows   int
}

// queryResultMeta is every QueryResult field except Rows. Keep it in step
// with QueryResult; TestResultBudgetReusesEncodedRows compares both encodings.
type queryResultMeta struct {
	Columns        []QueryColumn `json:"columns"`
	RowCount       int64         `json:"rowCount"`
	DurationMs     float64       `json:"durationMs"`
	Truncated      bool          `json:"truncated"`
	PayloadBytes   int64         `json:"payloadBytes,omitempty"`
	LimitReason    string        `json:"limitReason,omitempty"`
	HasMore        *bool         `json:"hasMore,omitempty"`
	NextCursor     string        `json:"nextCursor,omitempty"`
	PaginationMode string        `json:"paginationMode,omitempty"`
}

// MarshalJSON writes the rows the result budget already encoded, so the Wails
// callback does not encode every value again. A result built without a
// budget, or whose rows changed length afterwards, uses ordinary encoding.
func (r QueryResult) MarshalJSON() ([]byte, error) {
	type wire QueryResult
	if r.encoded == nil || r.encoded.rows != len(r.Rows) {
		w := wire(r)
		if w.Rows == nil {
			w.Rows = [][]any{}
		}
		return json.Marshal(w)
	}
	columns := r.Columns
	if columns == nil {
		columns = []QueryColumn{}
	}
	meta, err := json.Marshal(queryResultMeta{
		Columns: columns, RowCount: r.RowCount, DurationMs: r.DurationMs, Truncated: r.Truncated,
		PayloadBytes: r.PayloadBytes, LimitReason: r.LimitReason, HasMore: r.HasMore,
		NextCursor: r.NextCursor, PaginationMode: r.PaginationMode,
	})
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(`{"rows":[],`)+r.encoded.size+len(meta))
	out = append(out, `{"rows":[`...)
	for _, chunk := range r.encoded.chunks {
		out = append(out, chunk...)
	}
	out = append(out, "],"...)
	return append(out, meta[1:]...), nil
}

var (
	_ io.Writer      = (*rowWriter)(nil)
	_ json.Marshaler = QueryResult{}
)
