// Package sqlite ports apps/sidecar/src/adapters/sqlite.ts on
// modernc.org/sqlite. better-sqlite3 runs serialized, so user SQL keeps a
// single session connection that mirrors its semantics.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

const (
	sqlitePageCacheKiB = 8 * 1024
	sqliteMmapBytes    = 0
	// sqliteBusyTimeout lets a connection wait for another one's lock (the
	// session committing while a metadata read holds SHARED) instead of
	// failing at once with "database is locked".
	sqliteBusyTimeout = 5 * time.Second
	// sqliteReadPoolSize bounds the metadata/preview pool: enough for the
	// sidebar, a table view and stats to run beside a long query.
	sqliteReadPoolSize = 4
	sqliteMemoryPath   = ":memory:"
	// sqliteExactCountLimit bounds the rows a stats count walks before it
	// switches to an estimate: about 10 ms warm and 20-30 ms cold per table,
	// whether the table holds one million rows or ten.
	sqliteExactCountLimit = 100_000
)

// Adapter keeps two handles on a file database. session is the one
// connection that runs user SQL, so BEGIN/COMMIT, TEMP tables, ATTACH and
// PRAGMAs carry across RunQuery calls as with better-sqlite3. db is a small
// pool for metadata, previews and stats, so a long user query no longer
// blocks schema browsing. An in-memory database exists once per connection,
// so there db and session are the same single connection.
type Adapter struct {
	db           *sql.DB
	session      *sql.DB
	path         string
	previewScope string
}

// connectionPragmas bound each connection's native cache and spill
// sort/join work to disk, so a large database file does not require
// proportionally large app RAM, and set the busy timeout. They travel in the
// DSN because the driver then runs them on every connection it opens, which
// a one-off Exec on a pool would not.
func connectionPragmas() string {
	return fmt.Sprintf("_pragma=busy_timeout(%d)&_pragma=mmap_size(%d)&_pragma=cache_size(-%d)&_pragma=temp_store(FILE)",
		sqliteBusyTimeout.Milliseconds(), sqliteMmapBytes, sqlitePageCacheKiB)
}

// isMemoryPath reports a database that exists only inside one connection.
func isMemoryPath(path string) bool {
	return path == sqliteMemoryPath || strings.HasPrefix(path, "file::memory:") || strings.Contains(path, "mode=memory")
}

// openHandle opens dsn with at most maxConns connections.
func openHandle(dsn string, maxConns int) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(maxConns)
	// Ping opens the first connection, so a bad pragma fails here rather
	// than on the first query.
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func New(cp engines.ConnProfile) (*Adapter, error) {
	if cp.FilePath == "" {
		return nil, errors.New("SQLite file path is required")
	}
	dsn := "file:" + uriPath(cp.FilePath) + "?" + connectionPragmas()
	session, err := openHandle(dsn, 1)
	if err != nil {
		return nil, err
	}
	a := &Adapter{db: session, session: session, path: cp.FilePath, previewScope: engines.NewPreviewScope(engines.KindSQLite)}
	if !isMemoryPath(cp.FilePath) {
		if a.db, err = openHandle(dsn, sqliteReadPoolSize); err != nil {
			session.Close()
			return nil, err
		}
	}
	return a, nil
}

// NewMCP opens the file read-only for the MCP listener — the TS worker ran
// better-sqlite3 with readonly+fileMustExist in a child process; a goroutine
// world just needs the same read-only guarantee plus a ctx deadline.
func NewMCP(filePath string) (*Adapter, error) {
	if filePath == "" {
		return nil, errors.New("SQLite file path is required")
	}
	db, err := openReadOnly(filePath)
	if err != nil {
		return nil, err
	}
	return &Adapter{db: db, session: db, path: filePath, previewScope: engines.NewPreviewScope(engines.KindSQLite)}, nil
}

// readOnlyDSN opens the file with mode=ro and has the driver run
// PRAGMA query_only on every connection it opens, so a reconnect cannot drop
// the guard. query_only also covers temp and attached databases.
func readOnlyDSN(path string) string {
	return "file:" + uriPath(path) + "?mode=ro&_pragma=query_only(1)&" + connectionPragmas()
}

// uriPath turns a filesystem path into the path part of a SQLite file: URI.
// A relative path stays relative, and a Windows drive path gets the leading
// slash SQLite expects (file:/C:/data.db). Only the characters that would end
// the path or start an escape are percent-encoded.
func uriPath(path string) string {
	return uriPathFor(runtime.GOOS, path)
}

// uriPathFor is uriPath for a given GOOS. Only Windows has drive letters, so
// a POSIX relative name such as a:b.db stays relative.
func uriPathFor(goos, path string) string {
	p := filepath.ToSlash(path)
	if goos == "windows" {
		p = strings.ReplaceAll(p, `\`, "/")
		// Only an absolute drive path gets the URI's leading slash. A
		// drive-relative one (C:foo.db) stays as typed, since "/C:foo.db"
		// names another file. (Why)
		if len(p) >= 3 && p[1] == ':' && p[2] == '/' && isDriveLetter(p[0]) {
			p = "/" + p
		}
	}
	return strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(p)
}

func isDriveLetter(c byte) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}

// openReadOnly opens a separate handle that SQLite itself keeps read-only.
// query_only rides in the DSN, so every pooled connection carries it.
func openReadOnly(path string) (*sql.DB, error) {
	return openHandle(readOnlyDSN(path), sqliteReadPoolSize)
}

func esc(id string) string { return engines.QuoteIdentifier(engines.KindSQLite, id) }

func normalizeValue(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

// isSearchableColumn skips binary/blob columns and non-numeric columns when searching strings,
// avoiding expensive per-row string conversions on millions of numeric/blob rows. (How / Why / What)
func isSearchableColumn(colType string, search string) bool {
	t := strings.ToLower(colType)
	// Skip blobs/binary: string LIKE does not match binary without casting
	if strings.Contains(t, "blob") || strings.Contains(t, "binary") || strings.Contains(t, "bytea") {
		return false
	}
	// Textual columns are always searched
	if t == "" || strings.Contains(t, "char") || strings.Contains(t, "text") ||
		strings.Contains(t, "clob") || strings.Contains(t, "string") ||
		strings.Contains(t, "json") || strings.Contains(t, "uuid") {
		return true
	}
	// Numeric columns (int, real, float, numeric) only searched if search term is numeric
	isNumCol := strings.Contains(t, "int") || strings.Contains(t, "real") ||
		strings.Contains(t, "float") || strings.Contains(t, "double") ||
		strings.Contains(t, "numeric") || strings.Contains(t, "decimal")
	if isNumCol {
		return isNumericString(search)
	}
	return true
}

func isNumericString(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' && r != '-' && r != '+' {
			return false
		}
	}
	return true
}

// Read declared types before scanning so empty and capped pages retain their
// metadata, while the shared collector bounds complete normalized rows.
func collectRows(rows *sql.Rows, maxRows int64, budget *engines.ResultBudget) ([]engines.QueryColumn, [][]any, bool, error) {
	names, err := rows.Columns()
	if err != nil {
		return nil, nil, false, err
	}
	types, _ := rows.ColumnTypes()
	qcols := make([]engines.QueryColumn, len(names))
	for i, name := range names {
		typ := ""
		if i < len(types) {
			typ = types[i].DatabaseTypeName()
		}
		qcols[i] = engines.QueryColumn{Name: name, Type: strings.ToLower(typ)}
	}
	return engines.CollectSQLRows(rows, qcols, maxRows, normalizeValue, budget)
}

func (a *Adapter) TestConnection(ctx context.Context) (*engines.TestConnectionResult, error) {
	var version string
	if err := a.db.QueryRowContext(ctx, "SELECT sqlite_version() AS version").Scan(&version); err != nil {
		return nil, err
	}
	return &engines.TestConnectionResult{Success: true, ServerVersion: version}, nil
}

func (a *Adapter) ListDatabases(ctx context.Context) ([]engines.DatabaseInfo, error) {
	return []engines.DatabaseInfo{{Name: "main"}}, nil
}

func (a *Adapter) ListSchemas(ctx context.Context, _ *string) ([]engines.SchemaInfo, error) {
	return []engines.SchemaInfo{{Name: "main"}}, nil
}

// userTables is the shared sqlite_master filter the TS adapter reuses in
// three places (vec0 clauses kept verbatim from the source port).
const userTablesQuery = `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND sql NOT LIKE '%vec0%' ORDER BY name`

func (a *Adapter) ListTables(ctx context.Context, _ *string) ([]engines.TableInfo, error) {
	rows, err := a.db.QueryContext(ctx, userTablesQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []engines.TableInfo{}
	for rows.Next() {
		var t engines.TableInfo
		if err := rows.Scan(&t.Name); err != nil {
			return nil, err
		}
		t.ID = t.Name
		out = append(out, t)
	}
	return out, rows.Err()
}

func (a *Adapter) SearchSchema(ctx context.Context, input engines.SchemaSearchInput) ([]engines.SchemaSearchMatch, error) {
	term := "%" + input.Query + "%"
	limit := int64(50)
	if input.Limit != nil {
		limit = int64(*input.Limit)
	}
	out := []engines.SchemaSearchMatch{}

	rows, err := a.db.QueryContext(ctx,
		`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND sql NOT LIKE '%vec0%' AND name LIKE ? ORDER BY name LIMIT ?`,
		term, limit)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, engines.SchemaSearchMatch{Schema: "main", Table: name, MatchType: "table"})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if int64(len(out)) < limit {
		allTables, err := a.db.QueryContext(ctx, userTablesQuery)
		if err != nil {
			return nil, err
		}
		var names []string
		for allTables.Next() {
			var name string
			if err := allTables.Scan(&name); err != nil {
				allTables.Close()
				return nil, err
			}
			names = append(names, name)
		}
		allTables.Close()
		if err := allTables.Err(); err != nil {
			return nil, err
		}

		needle := strings.ToLower(input.Query)
		colLimit := limit - int64(len(out))
		var colCount int64
		for _, tbl := range names {
			if colCount >= colLimit {
				break
			}
			cols, err := a.db.QueryContext(ctx, "SELECT name, type FROM pragma_table_info(?)", tbl)
			if err != nil {
				return nil, err
			}
			for cols.Next() {
				var colName, colType string
				if err := cols.Scan(&colName, &colType); err != nil {
					cols.Close()
					return nil, err
				}
				if strings.Contains(strings.ToLower(colName), needle) {
					out = append(out, engines.SchemaSearchMatch{
						Schema: "main", Table: tbl, Column: colName,
						ColumnType: colType, MatchType: "column",
					})
					colCount++
					if colCount >= colLimit {
						break
					}
				}
			}
			cols.Close()
		}
	}
	return out, nil
}

// tableColumns fetches column info then FK info sequentially — on an
// in-memory database the pool is one connection, so a nested query while
// rows are open would deadlock.
func (a *Adapter) tableColumns(ctx context.Context, table string) ([]engines.ColumnInfo, error) {
	rows, err := a.db.QueryContext(ctx,
		"SELECT name, type, \"notnull\", dflt_value, pk FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	var out []engines.ColumnInfo
	for rows.Next() {
		var c engines.ColumnInfo
		var notnull, pk int
		var def sql.NullString
		if err := rows.Scan(&c.Name, &c.Type, &notnull, &def, &pk); err != nil {
			rows.Close()
			return nil, err
		}
		if c.Type == "" {
			c.Type = "text"
		}
		c.Nullable = notnull == 0
		if def.Valid {
			s := def.String
			c.Default = &s
		}
		c.PrimaryKey = pk > 0
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Rowid-alias INTEGER PRIMARY KEY is non-null despite PRAGMA notnull=0.
	// Composite keys and inline DESC have a PK index instead of a rowid alias.
	pkCount := 0
	for _, column := range out {
		if column.PrimaryKey {
			pkCount++
		}
	}
	if pkCount == 1 {
		for i := range out {
			if out[i].PrimaryKey && out[i].Nullable && strings.EqualFold(out[i].Type, "INTEGER") {
				var pkIndexes int
				if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_index_list(?) WHERE origin = 'pk'", table).Scan(&pkIndexes); err != nil {
					return nil, err
				}
				if pkIndexes == 0 {
					out[i].Nullable = false
				}
			}
		}
	}

	fkRows, err := a.db.QueryContext(ctx,
		"SELECT \"table\", \"from\", \"to\" FROM pragma_foreign_key_list(?)", table)
	if err != nil {
		return nil, err
	}
	fks := map[string]engines.ColumnForeignKey{}
	for fkRows.Next() {
		var tbl, from, to string
		if err := fkRows.Scan(&tbl, &from, &to); err != nil {
			fkRows.Close()
			return nil, err
		}
		fks[from] = engines.ColumnForeignKey{Table: tbl, Column: to}
	}
	fkRows.Close()
	if err := fkRows.Err(); err != nil {
		return nil, err
	}

	for i := range out {
		if fk, ok := fks[out[i].Name]; ok {
			fkCopy := fk
			out[i].ForeignKey = &fkCopy
		}
	}
	return out, nil
}

func (a *Adapter) GetTableColumns(ctx context.Context, tableID string) ([]engines.ColumnInfo, error) {
	return a.tableColumns(ctx, tableID)
}

func (a *Adapter) GetCompletions(ctx context.Context, _ *string) ([]engines.TableCompletions, error) {
	tables, err := a.ListTables(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := make([]engines.TableCompletions, 0, len(tables))
	for _, t := range tables {
		cols, err := a.tableColumns(ctx, t.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, engines.TableCompletions{Name: t.Name, Columns: cols})
	}
	return out, nil
}

func (a *Adapter) GetTableIndexes(ctx context.Context, tableID string) ([]engines.IndexInfo, error) {
	rows, err := a.db.QueryContext(ctx,
		"SELECT name, \"unique\", origin FROM pragma_index_list(?)", tableID)
	if err != nil {
		return nil, err
	}
	var out []engines.IndexInfo
	for rows.Next() {
		var idx engines.IndexInfo
		var unique int
		var origin string
		if err := rows.Scan(&idx.Name, &unique, &origin); err != nil {
			rows.Close()
			return nil, err
		}
		idx.Unique = unique != 0
		idx.Primary = origin == "pk"
		out = append(out, idx)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range out {
		colRows, err := a.db.QueryContext(ctx, "SELECT name FROM pragma_index_info(?)", out[i].Name)
		if err != nil {
			return nil, err
		}
		for colRows.Next() {
			var c string
			if err := colRows.Scan(&c); err != nil {
				colRows.Close()
				return nil, err
			}
			out[i].Columns = append(out[i].Columns, c)
		}
		colRows.Close()
		if err := colRows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Direct calls resolve metadata here; the service passes its cached copy
// through the optional method so paging does not repeat schema reads.
func (a *Adapter) PreviewRows(ctx context.Context, input engines.PreviewRowsInput) (*engines.QueryResult, error) {
	columns, err := a.tableColumns(ctx, input.TableID)
	if err != nil {
		return nil, err
	}
	return a.PreviewRowsWithColumns(ctx, input, columns)
}

// Compose seek predicates with the existing search clause; every unsupported
// key/order stays on explicit offset paging using the same bounded collector.
func (a *Adapter) PreviewRowsWithColumns(ctx context.Context, input engines.PreviewRowsInput, columns []engines.ColumnInfo) (*engines.QueryResult, error) {
	input = engines.ScopePreview(input, a.previewScope)
	start := time.Now()
	limit, offset, err := engines.PreviewBounds(input)
	if err != nil {
		return nil, err
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	budget := engines.NewResultBudget(parent, cancel, limit, engines.MaxPreviewResultBytes)
	key := engines.PreviewPrimaryKey(engines.KindSQLite, columns)
	seek, err := engines.UsePreviewCursor(input, key, offset)
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	var params []any
	sb.WriteString("SELECT * FROM ")
	sb.WriteString(esc(input.TableID))

	if input.Search != "" {
		var targetCols []string
		for _, col := range columns {
			if input.SearchColumn != "" && col.Name != input.SearchColumn {
				continue
			}
			if isSearchableColumn(col.Type, input.Search) {
				targetCols = append(targetCols, col.Name)
			}
		}
		if len(targetCols) > 0 {
			clauses := make([]string, len(targetCols))
			for i, name := range targetCols {
				if input.MatchCase {
					clauses[i] = "instr(" + esc(name) + ", ?) > 0"
					params = append(params, input.Search)
				} else {
					clauses[i] = esc(name) + " LIKE ?"
					params = append(params, "%"+input.Search+"%")
				}
			}
			sb.WriteString(" WHERE (")
			sb.WriteString(strings.Join(clauses, " OR "))
			sb.WriteString(")")
		} else {
			sb.WriteString(" WHERE 1 = 0")
		}
	}

	if seek && input.Cursor != "" {
		value, err := engines.DecodePreviewCursor(input, *key)
		if err != nil {
			return nil, err
		}
		if input.Search != "" {
			sb.WriteString(" AND ")
		} else {
			sb.WriteString(" WHERE ")
		}
		sb.WriteString(esc(key.Name))
		if input.SortDirection == "desc" {
			sb.WriteString(" < ?")
		} else {
			sb.WriteString(" > ?")
		}
		params = append(params, value)
	}
	orderColumn := input.SortColumn
	if orderColumn == "" && key != nil {
		orderColumn = key.Name
	}
	// The key follows the sort column so OFFSET pages stay exact when values tie.
	if orderBy := engines.PreviewOrderBy(columns, orderColumn, input.SortDirection, esc); orderBy != "" {
		sb.WriteString(" ORDER BY " + orderBy)
	}
	sb.WriteString(" LIMIT ?")
	params = append(params, limit+1)
	if !seek {
		sb.WriteString(" OFFSET ?")
		params = append(params, offset)
	}

	rows, err := a.db.QueryContext(ctx, sb.String(), params...)
	if err != nil {
		return nil, err
	}
	qcols, resultRows, truncated, err := collectRows(rows, limit, budget)
	rows.Close()
	if err != nil {
		return nil, err
	}
	result := budget.Apply(&engines.QueryResult{
		Columns:    qcols,
		Rows:       resultRows,
		RowCount:   int64(len(resultRows)),
		DurationMs: float64(time.Since(start).Microseconds()) / 1000.0,
		Truncated:  truncated,
	})
	return engines.FinishPreview(result, input, key, seek), nil
}

// returnsData mirrors better-sqlite3's stmt.returnsData check: statements
// with a result set go through query, writes through exec for changes count.
var returningStmt = regexp.MustCompile(`(?i)^\s*(SELECT|WITH|EXPLAIN|PRAGMA|VALUES)`)

func (a *Adapter) RunQuery(ctx context.Context, input engines.RunQueryInput) (*engines.QueryResult, error) {
	start := time.Now()
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	budget := engines.NewResultBudget(parent, cancel, engines.MaxGuiRows, engines.MaxGUIResultBytes)
	if !returningStmt.MatchString(input.Query) {
		res, err := a.session.ExecContext(ctx, input.Query, input.Params...)
		if err != nil {
			return nil, err
		}
		affected, _ := res.RowsAffected()
		return &engines.QueryResult{
			Columns:    []engines.QueryColumn{},
			Rows:       [][]any{},
			RowCount:   affected,
			DurationMs: float64(time.Since(start).Microseconds()) / 1000.0,
		}, nil
	}
	rows, err := a.session.QueryContext(ctx, input.Query, input.Params...)
	if err != nil {
		return nil, err
	}
	qcols, resultRows, truncated, err := collectRows(rows, engines.MaxGuiRows, budget)
	rows.Close()
	if err != nil {
		return nil, err
	}
	if resultRows == nil {
		resultRows = [][]any{}
	}
	return budget.Apply(&engines.QueryResult{
		Columns:    qcols,
		Rows:       resultRows,
		RowCount:   int64(len(resultRows)),
		DurationMs: float64(time.Since(start).Microseconds()) / 1000.0,
		Truncated:  truncated,
	}), nil
}

// RunQueryReadOnly runs the query on a separate read-only handle, used for
// connections marked read-only, so SQLite rejects any write the keyword
// screening missed.
func (a *Adapter) RunQueryReadOnly(ctx context.Context, input engines.RunQueryInput) (*engines.QueryResult, error) {
	start := time.Now()
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	db, err := openReadOnly(a.path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	budget := engines.NewResultBudget(parent, cancel, engines.MaxGuiRows, engines.MaxGUIResultBytes)
	rows, err := db.QueryContext(ctx, input.Query, input.Params...)
	if err != nil {
		return nil, err
	}
	qcols, resultRows, truncated, err := collectRows(rows, engines.MaxGuiRows, budget)
	rows.Close()
	if err != nil {
		return nil, err
	}
	if resultRows == nil {
		resultRows = [][]any{}
	}
	return budget.Apply(&engines.QueryResult{
		Columns:    qcols,
		Rows:       resultRows,
		RowCount:   int64(len(resultRows)),
		DurationMs: float64(time.Since(start).Microseconds()) / 1000.0,
		Truncated:  truncated,
	}), nil
}

// RunQueryBounded is the MCP read: ordinal rows (array mode), stops after
// maxRows+1 so a large result never materializes. The ctx deadline mirrors
// the worker-kill budget.
func (a *Adapter) RunQueryBounded(ctx context.Context, input engines.BoundedQueryInput) (*engines.BoundedQueryResult, error) {
	start := time.Now()
	rowLimit := input.MaxRows
	if rowLimit < 1 {
		rowLimit = 1
	}
	rows, err := a.db.QueryContext(ctx, input.Query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	types, _ := rows.ColumnTypes()
	qcols := make([]engines.QueryColumn, len(names))
	for i, name := range names {
		typ := "unknown"
		if i < len(types) && types[i].DatabaseTypeName() != "" {
			typ = strings.ToLower(types[i].DatabaseTypeName())
		}
		qcols[i] = engines.QueryColumn{Name: name, Type: typ}
	}
	out := [][]any{}
	truncated := false
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		vals := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		if int64(len(out)) < rowLimit {
			row := make([]any, len(vals))
			for i := range vals {
				row[i] = normalizeValue(vals[i])
			}
			out = append(out, row)
		} else {
			truncated = true
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &engines.BoundedQueryResult{
		Columns:    qcols,
		Rows:       out,
		DurationMs: float64(time.Since(start).Microseconds()) / 1000.0,
		Truncated:  truncated,
	}, nil
}

// clampEstimate converts a float estimate to int64 without overflow: a value
// at or past 2^63, possible with rowids near the int64 limit, would wrap to a
// negative count, so it saturates at math.MaxInt64.
func clampEstimate(v float64) int64 {
	if v >= math.MaxInt64 {
		return math.MaxInt64
	}
	if v < 0 {
		return 0
	}
	return int64(v)
}

// rowEstimate returns a table's row count without walking a large table
// (COUNT(*) reads every page: half a second cold on a 10M-row file); the stats views
// label it approximate. Up to sqliteExactCountLimit rows the count is exact
// and that limit bounds the walk. Beyond it, the rowid density of the first
// rows is scaled to the whole rowid range, which stays current; ANALYZE's
// sqlite_stat1 figure, which can be arbitrarily stale, serves only WITHOUT
// ROWID tables; with neither, the limit stands as a lower bound.
func (a *Adapter) rowEstimate(ctx context.Context, table string) (int64, error) {
	var counted int64
	if err := a.db.QueryRowContext(ctx,
		fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM %s LIMIT %d)", esc(table), sqliteExactCountLimit+1)).Scan(&counted); err != nil {
		return 0, err
	}
	if counted <= sqliteExactCountLimit {
		return counted, nil
	}
	// edge is the rowid of row limit+1, so limit+1 rows span [low, edge].
	// Separate subqueries keep min/max on SQLite's one-seek optimization.
	// Float math keeps extreme rowids from overflowing the range.
	var low, high, edge int64
	if err := a.db.QueryRowContext(ctx,
		fmt.Sprintf("SELECT (SELECT min(rowid) FROM %[1]s), (SELECT max(rowid) FROM %[1]s), (SELECT rowid FROM %[1]s ORDER BY rowid LIMIT 1 OFFSET %[2]d)", esc(table), sqliteExactCountLimit),
	).Scan(&low, &high, &edge); err == nil && edge > low {
		density := float64(sqliteExactCountLimit+1) / (float64(edge) - float64(low) + 1)
		return clampEstimate(math.Round((float64(high) - float64(low) + 1) * density)), nil
	}
	// A missing sqlite_stat1 or a table it does not cover leaves the bound.
	var analyzed sql.NullInt64
	if err := a.db.QueryRowContext(ctx,
		"SELECT max(CAST(stat AS INTEGER)) FROM sqlite_stat1 WHERE tbl = ?", table).Scan(&analyzed); err == nil && analyzed.Int64 > counted {
		return analyzed.Int64, nil
	}
	return counted, nil
}

func (a *Adapter) GetTableStats(ctx context.Context, tableID string) (*engines.TableStats, error) {
	stats := &engines.TableStats{TableID: tableID, Name: tableID, Schema: "main"}
	var err error
	if stats.RowEstimate, err = a.rowEstimate(ctx, tableID); err != nil {
		return nil, err
	}
	if err := a.db.QueryRowContext(ctx,
		"SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()").Scan(&stats.TotalBytes); err != nil {
		return nil, err
	}
	stats.NLiveTup = stats.RowEstimate
	return stats, nil
}

func (a *Adapter) GetIndexStats(ctx context.Context, tableID string) ([]engines.IndexStats, error) {
	indexes, err := a.GetTableIndexes(ctx, tableID)
	if err != nil {
		return nil, err
	}
	out := make([]engines.IndexStats, len(indexes))
	for i, idx := range indexes {
		out[i] = engines.IndexStats{
			Name:    idx.Name,
			Table:   tableID,
			Columns: idx.Columns,
			Unique:  idx.Unique,
			Primary: idx.Primary,
		}
	}
	return out, nil
}

func (a *Adapter) GetDatabaseSizes(ctx context.Context, _ *string) ([]engines.DatabaseSize, error) {
	rows, err := a.db.QueryContext(ctx,
		"SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name != 'dbstat' AND sql NOT LIKE '%vec0%' ORDER BY name")
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var totalSize int64
	if err := a.db.QueryRowContext(ctx,
		"SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()").Scan(&totalSize); err != nil {
		return nil, err
	}

	out := make([]engines.DatabaseSize, 0, len(names))
	var totalRows int64
	counts := make([]int64, len(names))
	for i, name := range names {
		var err error
		if counts[i], err = a.rowEstimate(ctx, name); err != nil {
			return nil, err
		}
		totalRows += counts[i]
	}
	for i, name := range names {
		var size int64
		if totalRows > 0 {
			size = counts[i] * totalSize / totalRows
		}
		out = append(out, engines.DatabaseSize{
			Schema: "main", Table: name, SizeBytes: size,
			TotalBytes: size, RowEstimate: counts[i],
		})
	}
	return out, nil
}

func (a *Adapter) GetActiveConnections(ctx context.Context) ([]engines.ConnectionInfo, error) {
	return []engines.ConnectionInfo{{
		PID:             1,
		Usename:         "sqlite",
		ApplicationName: "kamehadb",
		BackendStart:    time.Now().UTC().Format(time.RFC3339),
		State:           "active",
	}}, nil
}

func (a *Adapter) Close() error {
	err := a.db.Close()
	if a.session != a.db {
		err = errors.Join(err, a.session.Close())
	}
	return err
}

// TestSqliteConnection mirrors testSqliteConnection: open, probe, close.
func TestSqliteConnection(ctx context.Context, cp engines.ConnProfile) (*engines.TestConnectionResult, error) {
	if cp.FilePath == "" {
		return &engines.TestConnectionResult{Success: false, Message: "SQLite file path is required"}, nil
	}
	a, err := New(cp)
	if err != nil {
		return &engines.TestConnectionResult{Success: false, Message: err.Error()}, nil
	}
	defer a.Close()
	return a.TestConnection(ctx)
}
