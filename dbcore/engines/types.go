package engines

import "context"

// Result/metadata types mirror packages/shared/src/types.ts field-for-field
// (camelCase JSON keeps the generated Wails bindings shape-compatible).

// MaxGuiRows caps the maximum number of rows returned to the GUI in a single
// un-paginated query (50,000 rows). This prevents massive IPC transfers and
// WebKit heap saturation when queries accidentally match multi-million row tables.
const MaxGuiRows = 50000

type QueryColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable *bool  `json:"nullable,omitempty"`
}

// QueryResult rows are positional: Rows[i][j] is the value of Columns[j].
// Arrays keep duplicate column names and avoid a map per row; the frontend
// rebuilds keyed objects once in its API layer.
type QueryResult struct {
	Columns        []QueryColumn `json:"columns"`
	Rows           [][]any       `json:"rows"`
	RowCount       int64         `json:"rowCount"`
	DurationMs     float64       `json:"durationMs"`
	Truncated      bool          `json:"truncated"`
	PayloadBytes   int64         `json:"payloadBytes,omitempty"`
	LimitReason    string        `json:"limitReason,omitempty"`
	HasMore        *bool         `json:"hasMore,omitempty"`
	NextCursor     string        `json:"nextCursor,omitempty"`
	PaginationMode string        `json:"paginationMode,omitempty"`

	// encoded holds the JSON the result budget already produced for Rows, so
	// the Wails callback does not encode every value a second time. Rows must
	// not be edited in place once the budget has applied them: MarshalJSON
	// only notices a changed row count. No caller edits admitted rows today.
	// (Why / invariant)
	encoded *encodedRows
}

// ColumnIndex returns the position of the named column, or -1. A repeated
// name resolves to its last occurrence, matching keyed rows where the later
// value wins.
func (r *QueryResult) ColumnIndex(name string) int {
	for i := len(r.Columns) - 1; i >= 0; i-- {
		if r.Columns[i].Name == name {
			return i
		}
	}
	return -1
}

// Value returns the named column of row i, or nil when either is absent.
func (r *QueryResult) Value(i int, column string) any {
	j := r.ColumnIndex(column)
	if i < 0 || i >= len(r.Rows) || j < 0 || j >= len(r.Rows[i]) {
		return nil
	}
	return r.Rows[i][j]
}

type DatabaseInfo struct {
	Name string `json:"name"`
}

type SchemaInfo struct {
	Name string `json:"name"`
}

type TableInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Schema      string `json:"schema,omitempty"`
	Type        string `json:"type,omitempty"`
	RowEstimate *int64 `json:"rowEstimate,omitempty"`
}

type ColumnForeignKey struct {
	Schema string `json:"schema,omitempty"`
	Table  string `json:"table"`
	Column string `json:"column"`
}

// DefaultLiteral, DefaultExpression and DefaultSQL are ColumnInfo.DefaultKind
// values. MySQL reports Default as raw text, a literal or an expression;
// MariaDB reports it as SQL. Other engines, and snapshots taken before
// v2.2.0, leave the kind empty.
const (
	DefaultLiteral    = "literal"
	DefaultExpression = "expression"
	DefaultSQL        = "sql"
)

type ColumnInfo struct {
	Name             string            `json:"name"`
	Type             string            `json:"type"`
	Nullable         bool              `json:"nullable"`
	Default          *string           `json:"default"`
	DefaultKind      string            `json:"defaultKind,omitempty"`
	PrimaryKey       bool              `json:"primaryKey"`
	ForeignKey       *ColumnForeignKey `json:"foreignKey,omitempty"`
	IsVector         bool              `json:"isVector,omitempty"`
	VectorDimensions *int64            `json:"vectorDimensions,omitempty"`
}

type TableCompletions struct {
	Name    string       `json:"name"`
	Schema  string       `json:"schema,omitempty"`
	Columns []ColumnInfo `json:"columns"`
}

type IndexInfo struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique"`
	Primary bool     `json:"primary"`
	Method  string   `json:"method,omitempty"`
}

type SchemaSearchMatch struct {
	Schema     string `json:"schema"`
	Table      string `json:"table"`
	Column     string `json:"column,omitempty"`
	ColumnType string `json:"columnType,omitempty"`
	MatchType  string `json:"matchType"`
}

type SchemaSearchInput struct {
	Query  string `json:"query"`
	Schema string `json:"schema,omitempty"`
	Limit  *int   `json:"limit,omitempty"`
}

type PreviewFilter struct {
	Column   string `json:"column"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}

type PreviewRowsInput struct {
	// Set by the cached native adapter, never decoded from Wails or RPC input.
	previewScope   string          `json:"-"`
	TableID        string          `json:"tableId"`
	Schema         string          `json:"schema,omitempty"`
	Offset         *int64          `json:"offset,omitempty"`
	Limit          *int64          `json:"limit,omitempty"`
	SortColumn     string          `json:"sortColumn,omitempty"`
	SortDirection  string          `json:"sortDirection,omitempty"`
	Search         string          `json:"search,omitempty"`
	SearchColumn   string          `json:"searchColumn,omitempty"`
	MatchCase      bool            `json:"matchCase,omitempty"`
	Filters        []PreviewFilter `json:"filters,omitempty"`
	Cursor         string          `json:"cursor,omitempty"`
	PaginationMode string          `json:"paginationMode,omitempty"`
	RequestID      *string         `json:"requestId,omitempty"`
}

type RunQueryInput struct {
	Query     string  `json:"query"`
	Params    []any   `json:"params,omitempty"`
	RequestID *string `json:"requestId,omitempty"`
}

type TestConnectionResult struct {
	Success       bool     `json:"success"`
	Message       string   `json:"message,omitempty"`
	ServerVersion string   `json:"serverVersion,omitempty"`
	LatencyMs     *float64 `json:"latencyMs,omitempty"`
}

type IndexStats struct {
	Name         string   `json:"name"`
	Table        string   `json:"table"`
	Columns      []string `json:"columns"`
	Unique       bool     `json:"unique"`
	Primary      bool     `json:"primary"`
	Method       string   `json:"method,omitempty"`
	SizeBytes    int64    `json:"sizeBytes"`
	Scans        int64    `json:"scans"`
	Reads        int64    `json:"reads"`
	UsagePercent float64  `json:"usagePercent"`
}

type TableStats struct {
	TableID         string  `json:"tableId"`
	Name            string  `json:"name"`
	Schema          string  `json:"schema"`
	RowEstimate     int64   `json:"rowEstimate"`
	TotalBytes      int64   `json:"totalBytes"`
	IndexesBytes    int64   `json:"indexesBytes"`
	ToastBytes      int64   `json:"toastBytes"`
	BloatBytes      int64   `json:"bloatBytes"`
	BloatPercent    float64 `json:"bloatPercent"`
	LastVacuum      *string `json:"lastVacuum"`
	LastAutovacuum  *string `json:"lastAutovacuum"`
	LastAnalyze     *string `json:"lastAnalyze"`
	LastAutoanalyze *string `json:"lastAutoanalyze"`
	VacuumCount     int64   `json:"vacuumCount"`
	AutovacuumCount int64   `json:"autovacuumCount"`
	NLiveTup        int64   `json:"nLiveTup"`
	NDeadTup        int64   `json:"nDeadTup"`
}

type DatabaseSize struct {
	Schema      string `json:"schema"`
	Table       string `json:"table"`
	SizeBytes   int64  `json:"sizeBytes"`
	IndexBytes  int64  `json:"indexBytes"`
	TotalBytes  int64  `json:"totalBytes"`
	RowEstimate int64  `json:"rowEstimate"`
}

type ConnectionInfo struct {
	PID             int64   `json:"pid"`
	Usename         string  `json:"usename"`
	ApplicationName string  `json:"applicationName"`
	ClientAddr      *string `json:"clientAddr"`
	BackendStart    string  `json:"backendStart"`
	State           string  `json:"state"`
	Query           *string `json:"query"`
	QueryStart      *string `json:"queryStart"`
	WaitEventType   *string `json:"waitEventType"`
	WaitEvent       *string `json:"waitEvent"`
	DurationSeconds float64 `json:"durationSeconds"`
}

// BoundedQuery* mirror the MCP bounded-read contract (sidecar mcp/types.ts):
// array rows preserve duplicate column names that map rows would collapse.
type BoundedQueryInput struct {
	Query   string `json:"query"`
	MaxRows int64  `json:"maxRows"`
}

type BoundedQueryResult struct {
	Columns    []QueryColumn `json:"columns"`
	Rows       [][]any       `json:"rows"`
	DurationMs float64       `json:"durationMs"`
	Truncated  bool          `json:"truncated"`
}

// BoundedReader is the MCP-only bounded read (TS runQueryBounded).
type BoundedReader interface {
	RunQueryBounded(ctx context.Context, input BoundedQueryInput) (*BoundedQueryResult, error)
}
