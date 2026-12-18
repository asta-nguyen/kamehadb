package schema

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

// Dialects from shared DIALECT / DIALECT_BY_KIND.
const (
	DialectPostgres   = "postgresql"
	DialectMySQL      = "mysql"
	DialectSQLite     = "sqlite"
	DialectSQLServer  = "sqlserver"
	DialectOracle     = "oracle"
	DialectClickHouse = "clickhouse"
	DialectDuckDB     = "duckdb"
	defaultDialect    = DialectPostgres
)

// ResolveDialect ports resolveDialect — non-SQL kinds default to postgresql.
func ResolveDialect(kind string) string {
	switch kind {
	case engines.KindPostgres:
		return DialectPostgres
	case engines.KindMySQL, engines.KindMariaDB:
		return DialectMySQL
	case engines.KindSQLite:
		return DialectSQLite
	case engines.KindSQLServer:
		return DialectSQLServer
	case engines.KindOracle:
		return DialectOracle
	case engines.KindClickHouse:
		return DialectClickHouse
	case engines.KindDuckDB:
		return DialectDuckDB
	default:
		return defaultDialect
	}
}

// quoteIdent quotes one identifier with the dialect's own quoting rules.
// MySQL/MariaDB and ClickHouse use backticks (double quotes are string
// literals in MySQL's default sql_mode), SQL Server uses brackets, and the
// rest use ANSI double quotes.
func quoteIdent(dialect, id string) string {
	switch dialect {
	case DialectMySQL, DialectClickHouse:
		return "`" + strings.ReplaceAll(id, "`", "``") + "`"
	case DialectSQLServer:
		return "[" + strings.ReplaceAll(id, "]", "]]") + "]"
	default:
		return `"` + strings.ReplaceAll(id, `"`, `""`) + `"`
	}
}

func splitTableID(tableID string) []string {
	var parts []string
	for _, p := range strings.Split(tableID, ".") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

func quoteTableID(dialect, tableID string) string {
	parts := splitTableID(tableID)
	for i, p := range parts {
		parts[i] = quoteIdent(dialect, p)
	}
	return strings.Join(parts, ".")
}

// quoteIndexName qualifies an index name with the table's schema where the
// dialect keeps indexes in a schema namespace (DROP INDEX on PostgreSQL,
// DuckDB, SQLite and Oracle; CREATE INDEX on Oracle).
func quoteIndexName(dialect, tableID, name string) string {
	parts := splitTableID(tableID)
	if len(parts) < 2 {
		return quoteIdent(dialect, name)
	}
	prefix := quoteTableID(dialect, strings.Join(parts[:len(parts)-1], "."))
	return prefix + "." + quoteIdent(dialect, name)
}

func formatColumns(dialect string, columns []string) string {
	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = quoteIdent(dialect, c)
	}
	return strings.Join(quoted, ", ")
}

func formatColumnDefinition(dialect string, c *ColumnSnapshot, includePK bool) string {
	parts := []string{quoteIdent(dialect, c.Name), c.Type}
	switch dialect {
	case DialectClickHouse:
		// Nullability lives in the type (Nullable(T)); keys live in ORDER BY.
		if c.Default != nil {
			parts = append(parts, "DEFAULT "+*c.Default)
		}
	case DialectOracle:
		// Oracle requires DEFAULT before column constraints.
		if c.Default != nil {
			parts = append(parts, "DEFAULT "+*c.Default)
		}
		if includePK && c.PrimaryKey {
			parts = append(parts, "PRIMARY KEY")
		}
		if !c.Nullable {
			parts = append(parts, "NOT NULL")
		}
	default:
		if includePK && c.PrimaryKey {
			parts = append(parts, "PRIMARY KEY")
		}
		if !c.Nullable {
			parts = append(parts, "NOT NULL")
		}
		if c.Default != nil {
			def := *c.Default
			if dialect == DialectMySQL {
				def = mysqlDefault(c)
			}
			parts = append(parts, "DEFAULT "+def)
		}
	}
	return strings.Join(parts, " ")
}

var (
	mysqlNowDefault = regexp.MustCompile(`(?i)^(current_timestamp|now|localtime|localtimestamp)(\(\d*\))?$`)
	mysqlBitLiteral = regexp.MustCompile(`(?i)^b'[01]*'$`)
	mysqlNumeric    = regexp.MustCompile(`(?i)^(tinyint|smallint|mediumint|int|integer|bigint|decimal|dec|numeric|fixed|float|double|real|year)\b`)
	mysqlTemporal   = regexp.MustCompile(`(?i)^(timestamp|datetime|date|time)\b`)
	mysqlBitType    = regexp.MustCompile(`(?i)^bit\b`)
	mysqlFuncCall   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\s*\(.*\)$`)
	// TEXT, BLOB, JSON and spatial columns take a default only as a
	// parenthesized expression (MySQL 8.0.13+).
	mysqlExprOnly = regexp.MustCompile(`(?i)^(tinytext|text|mediumtext|longtext|tinyblob|blob|mediumblob|longblob|json|geometry|point|linestring|polygon|multipoint|multilinestring|multipolygon|geometrycollection|geomcollection)\b`)
)

// mysqlDefault writes a column default as MySQL DDL from what the snapshot
// holds (see ColumnSnapshot.DefaultKind). (What)
//
// MySQL reports a literal unquoted and an expression with its quotes
// backslash-escaped. A literal that only looks like CURRENT_TIMESTAMP, a bit
// value or a number stays a string unless the column type takes it, so a
// VARCHAR default 'CURRENT_TIMESTAMP' is not turned into an expression.
// Snapshots from before v2.2.0 carry no kind and hold MySQL's raw text, or
// MariaDB's SQL: quoted, NULL, numeric, temporal, bit and function-call
// values are kept as SQL and any other bare text is quoted, since an
// unquoted string literal is by far the common case there. (Why / How)
func mysqlDefault(c *ColumnSnapshot) string {
	raw := *c.Default
	temporal := mysqlTemporal.MatchString(c.Type)
	keepsLiteral := func(v string) bool {
		return (temporal && mysqlNowDefault.MatchString(v)) ||
			(mysqlBitType.MatchString(c.Type) && mysqlBitLiteral.MatchString(v)) ||
			(mysqlNumeric.MatchString(c.Type) && isNumber(v))
	}
	quote := func(v string) string {
		return "'" + strings.NewReplacer(`\`, `\\`, "'", "''").Replace(v) + "'"
	}
	var def string
	switch c.DefaultKind {
	case "expression":
		def = strings.NewReplacer(`\\`, `\`, `\'`, "'").Replace(raw)
		if !mysqlNowDefault.MatchString(def) {
			def = "(" + def + ")"
		}
	case "literal":
		if keepsLiteral(raw) {
			def = raw
		} else {
			def = quote(raw)
		}
	case "sql":
		def = raw
	default:
		switch {
		case strings.HasPrefix(raw, "'"), strings.HasPrefix(raw, "("), strings.EqualFold(raw, "NULL"),
			isNumber(raw), mysqlBitLiteral.MatchString(raw), mysqlNowDefault.MatchString(raw):
			def = raw
		case mysqlFuncCall.MatchString(raw):
			def = "(" + raw + ")"
		default:
			def = quote(raw)
		}
	}
	if mysqlExprOnly.MatchString(c.Type) && !strings.HasPrefix(def, "(") {
		def = "(" + def + ")"
	}
	return def
}

func isNumber(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

func buildCreateIndex(dialect, tableID string, ix *IndexSnapshot) string {
	if dialect == DialectClickHouse {
		return fmt.Sprintf("-- Add data-skipping index %s on %s manually (ClickHouse needs TYPE and GRANULARITY).",
			quoteIdent(dialect, ix.Name), quoteTableID(dialect, tableID))
	}
	unique := ""
	if ix.Unique {
		unique = "UNIQUE "
	}
	name := quoteIdent(dialect, ix.Name)
	if dialect == DialectOracle {
		// Unqualified, Oracle creates the index in the current user's schema.
		name = quoteIndexName(dialect, tableID, ix.Name)
	}
	return fmt.Sprintf("CREATE %sINDEX %s ON %s (%s);",
		unique, name, quoteTableID(dialect, tableID), formatColumns(dialect, ix.Columns))
}

func buildDropIndex(dialect, tableID string, ix *IndexSnapshot) string {
	switch dialect {
	case DialectMySQL:
		return fmt.Sprintf("DROP INDEX %s ON %s;", quoteIdent(dialect, ix.Name), quoteTableID(dialect, tableID))
	case DialectSQLServer:
		return fmt.Sprintf("DROP INDEX IF EXISTS %s ON %s;", quoteIdent(dialect, ix.Name), quoteTableID(dialect, tableID))
	case DialectClickHouse:
		return fmt.Sprintf("ALTER TABLE %s DROP INDEX IF EXISTS %s;", quoteTableID(dialect, tableID), quoteIdent(dialect, ix.Name))
	case DialectOracle:
		return fmt.Sprintf("DROP INDEX %s;", quoteIndexName(dialect, tableID, ix.Name))
	default:
		return fmt.Sprintf("DROP INDEX IF EXISTS %s;", quoteIndexName(dialect, tableID, ix.Name))
	}
}

func buildDropTable(dialect, tableID string) string {
	if dialect == DialectOracle {
		// DROP TABLE IF EXISTS only exists from Oracle 23ai.
		return fmt.Sprintf("DROP TABLE %s;", quoteTableID(dialect, tableID))
	}
	return fmt.Sprintf("DROP TABLE IF EXISTS %s;", quoteTableID(dialect, tableID))
}

// lengthTypes lists types that need a length or precision. SQL Server and
// Oracle snapshots store the bare DATA_TYPE, and running DDL with it would
// shrink the column (nvarchar means nvarchar(1)) or fail.
var lengthTypes = map[string]map[string]bool{
	DialectSQLServer: {
		"char": true, "varchar": true, "nchar": true, "nvarchar": true,
		"binary": true, "varbinary": true, "decimal": true, "numeric": true,
	},
	// Oracle snapshots keep precision only for NUMBER(p,0), so a bare NUMBER
	// may have lost its precision and scale.
	DialectOracle: {"char": true, "nchar": true, "varchar2": true, "nvarchar2": true, "raw": true, "number": true},
}

func incompleteType(dialect, typ string) bool {
	t := strings.ToLower(strings.TrimSpace(typ))
	return lengthTypes[dialect][t] && !strings.Contains(t, "(")
}

// commentOut keeps a statement for review without letting it run.
func commentOut(reason, stmt string) string {
	lines := strings.Split(stmt, "\n")
	for i := range lines {
		lines[i] = "-- " + lines[i]
	}
	return "-- " + reason + "\n" + strings.Join(lines, "\n")
}

// keepCommentLines makes every line of a review comment a comment. Table and
// column names can hold line breaks, and quoting does not protect them inside
// a "--" comment, so a name could otherwise end the comment and run as SQL.
// Executable statements keep their quoted names unchanged.
func keepCommentLines(stmt string) string {
	if !strings.HasPrefix(stmt, "--") || !strings.ContainsAny(stmt, "\r\n") {
		return stmt
	}
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(stmt), "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "--") {
			lines[i] = "-- " + l
		}
	}
	return strings.Join(lines, "\n")
}

func incompleteTypeNote(dialect, column, typ string) string {
	return fmt.Sprintf("Review: the snapshot has no length or precision for %s (%s); write the full type, then run:",
		quoteIdent(dialect, column), typ)
}

func buildAddColumn(dialect, tableID string, c *ColumnSnapshot) string {
	table := quoteTableID(dialect, tableID)
	def := formatColumnDefinition(dialect, c, false)
	var stmt string
	switch dialect {
	case DialectSQLServer:
		stmt = fmt.Sprintf("ALTER TABLE %s ADD %s;", table, def)
	case DialectOracle:
		stmt = fmt.Sprintf("ALTER TABLE %s ADD (%s);", table, def)
	default:
		stmt = fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s;", table, def)
	}
	if incompleteType(dialect, c.Type) {
		return commentOut(incompleteTypeNote(dialect, c.Name, c.Type), stmt)
	}
	return stmt
}

func reviewPKComment(dialect, tableID, column string) string {
	return fmt.Sprintf("-- Review primary key change for %s.%s manually.",
		quoteTableID(dialect, tableID), quoteIdent(dialect, column))
}

// changedFields reports which column fields a "changed" diff touches.
func changedFields(cd ColumnDiff) map[string]bool {
	out := map[string]bool{}
	for _, ch := range cd.Changes {
		out[ch.Field] = true
	}
	return out
}

func buildColumnAlter(dialect, tableID string, cd ColumnDiff) []string {
	fields := changedFields(cd)
	table := quoteTableID(dialect, tableID)
	col := quoteIdent(dialect, cd.ColumnName)
	after := cd.After
	var out []string

	switch dialect {
	case DialectMySQL:
		// MODIFY COLUMN restates the whole column; it covers type, nullability
		// and default in one statement.
		if fields["type"] || fields["nullable"] {
			out = append(out,
				"-- MODIFY COLUMN restates the full column: add AUTO_INCREMENT, charset or comment below before running if the column has them.",
				fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s;", table, formatColumnDefinition(dialect, after, false)))
		} else if fields["default"] {
			var def *string
			if after.Default != nil {
				d := mysqlDefault(after)
				def = &d
			}
			out = append(out, setDefaultANSI(table, col, def))
		}
	case DialectSQLServer:
		if fields["type"] || fields["nullable"] {
			null := "NULL"
			if !after.Nullable {
				null = "NOT NULL"
			}
			stmt := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s %s %s;", table, col, after.Type, null)
			if incompleteType(dialect, after.Type) {
				stmt = commentOut(incompleteTypeNote(dialect, cd.ColumnName, after.Type), stmt)
			}
			out = append(out, stmt)
		}
		if fields["default"] {
			if cd.Before != nil && cd.Before.Default != nil {
				out = append(out, fmt.Sprintf("-- Drop the existing default constraint on %s.%s manually (SQL Server names it).", table, col))
			}
			if after.Default != nil {
				out = append(out, fmt.Sprintf("ALTER TABLE %s ADD DEFAULT %s FOR %s;", table, *after.Default, col))
			}
		}
	case DialectOracle:
		if fields["type"] {
			stmt := fmt.Sprintf("ALTER TABLE %s MODIFY (%s %s);", table, col, after.Type)
			if incompleteType(dialect, after.Type) {
				stmt = commentOut(incompleteTypeNote(dialect, cd.ColumnName, after.Type), stmt)
			}
			out = append(out, stmt)
		}
		if fields["nullable"] {
			null := "NULL"
			if !after.Nullable {
				null = "NOT NULL"
			}
			out = append(out, fmt.Sprintf("ALTER TABLE %s MODIFY (%s %s);", table, col, null))
		}
		if fields["default"] {
			def := "NULL"
			if after.Default != nil {
				def = *after.Default
			}
			out = append(out, fmt.Sprintf("ALTER TABLE %s MODIFY (%s DEFAULT %s);", table, col, def))
		}
	case DialectClickHouse:
		if fields["type"] {
			out = append(out, fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s %s;", table, col, after.Type))
		} else if fields["nullable"] {
			out = append(out, fmt.Sprintf("-- Change nullability of %s.%s manually (wrap or unwrap Nullable(T)).", table, col))
		}
		if fields["default"] {
			if after.Default == nil {
				out = append(out, fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s REMOVE DEFAULT;", table, col))
			} else {
				out = append(out, fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s DEFAULT %s;", table, col, *after.Default))
			}
		}
	case DialectSQLite:
		var what []string
		for _, f := range []string{"type", "nullable", "default"} {
			if fields[f] {
				what = append(what, f)
			}
		}
		if len(what) > 0 {
			out = append(out, fmt.Sprintf("-- SQLite cannot alter %s of %s.%s in place: rebuild the table manually.",
				strings.Join(what, ", "), table, col))
		}
	default: // PostgreSQL, DuckDB
		if fields["type"] {
			out = append(out, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE %s;", table, col, after.Type))
		}
		if fields["nullable"] {
			action := "SET"
			if after.Nullable {
				action = "DROP"
			}
			out = append(out, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s %s NOT NULL;", table, col, action))
		}
		if fields["default"] {
			out = append(out, setDefaultANSI(table, col, after.Default))
		}
	}
	if fields["primaryKey"] {
		out = append(out, reviewPKComment(dialect, tableID, cd.ColumnName))
	}
	return out
}

func setDefaultANSI(table, col string, def *string) string {
	if def == nil {
		return fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT;", table, col)
	}
	return fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET DEFAULT %s;", table, col, *def)
}

func pushColumnChangeStatements(stmts []string, dialect, tableID string, cd ColumnDiff) []string {
	switch cd.Type {
	case "added":
		stmts = append(stmts, buildAddColumn(dialect, tableID, cd.Column))
		if cd.Column.PrimaryKey {
			stmts = append(stmts, reviewPKComment(dialect, tableID, cd.Column.Name))
		}
		return stmts
	case "removed":
		return append(stmts,
			fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s;", quoteTableID(dialect, tableID), quoteIdent(dialect, cd.Column.Name)))
	}
	if cd.After == nil {
		return stmts
	}
	return append(stmts, buildColumnAlter(dialect, tableID, cd)...)
}

func buildCreateTable(dialect string, td TableDiff) string {
	var pkCols []string
	for _, c := range td.Table.Columns {
		if c.PrimaryKey {
			pkCols = append(pkCols, c.Name)
		}
	}
	hasCompositePK := len(pkCols) > 1
	inlinePK := !hasCompositePK && dialect != DialectClickHouse
	defs := make([]string, len(td.Table.Columns))
	for i := range td.Table.Columns {
		defs[i] = "  " + formatColumnDefinition(dialect, &td.Table.Columns[i], inlinePK)
	}
	create := fmt.Sprintf("CREATE TABLE %s (\n%s", quoteTableID(dialect, td.TableID), strings.Join(defs, ",\n"))
	if dialect == DialectClickHouse {
		orderBy := "tuple()"
		if len(pkCols) > 0 {
			orderBy = "(" + formatColumns(dialect, pkCols) + ")"
		}
		// The snapshot does not record the engine, partitioning or sorting
		// key, so the guess below must not run unreviewed.
		return commentOut("Review: the snapshot has no ENGINE, PARTITION BY or ORDER BY for "+
			quoteTableID(dialect, td.TableID)+"; set them, then run:",
			create+"\n) ENGINE = MergeTree\nORDER BY "+orderBy+";")
	}
	if hasCompositePK {
		create += ",\n  PRIMARY KEY (" + formatColumns(dialect, pkCols) + ")"
	}
	create += "\n);"
	for _, c := range td.Table.Columns {
		if incompleteType(dialect, c.Type) {
			return commentOut(incompleteTypeNote(dialect, c.Name, c.Type), create)
		}
	}
	return create
}

// GenerateMigration ports generateMigrationFromDiff, writing DDL in the
// syntax of the given dialect. Changes a dialect cannot express in place are
// emitted as "-- ... manually" comments instead of invalid SQL.
func GenerateMigration(diff *DiffResult, dialect string) *MigrationResult {
	if dialect == "" {
		dialect = defaultDialect
	}
	stmts := []string{
		fmt.Sprintf("-- Migration: %s → %s", diff.FromSnapshot.CapturedAt, diff.ToSnapshot.CapturedAt),
		"",
	}
	for _, td := range diff.TableDiffs {
		switch td.Type {
		case "added":
			stmts = append(stmts, buildCreateTable(dialect, td))
			for i := range td.Table.Indexes {
				if !td.Table.Indexes[i].Primary {
					stmts = append(stmts, buildCreateIndex(dialect, td.TableID, &td.Table.Indexes[i]))
				}
			}
			stmts = append(stmts, "")
		case "removed":
			stmts = append(stmts, buildDropTable(dialect, td.TableID), "")
		case "changed":
			for _, cd := range td.ColumnDiffs {
				stmts = pushColumnChangeStatements(stmts, dialect, td.TableID, cd)
			}
			for _, id := range td.IndexDiffs {
				// Skip PK indexes — handled as PK constraint changes (manual review).
				isPrimary := (id.Type == "added" && id.Index.Primary) ||
					(id.Type == "removed" && id.Index.Primary) ||
					(id.Type == "changed" && (id.Before.Primary || id.After.Primary))
				if isPrimary {
					name := id.IndexName
					if id.Type != "changed" {
						name = id.Index.Name
					}
					stmts = append(stmts, fmt.Sprintf("-- Review primary key index %q manually.", name))
					continue
				}
				switch id.Type {
				case "added":
					stmts = append(stmts, buildCreateIndex(dialect, td.TableID, id.Index))
				case "removed":
					stmts = append(stmts, buildDropIndex(dialect, td.TableID, id.Index))
				case "changed":
					if dialect == DialectClickHouse {
						// The re-create can only be a review note (it needs TYPE and
						// GRANULARITY), so the drop must not run on its own either.
						stmts = append(stmts, commentOut("Review: the new index keeps this name, so add it under a temporary name (with TYPE and GRANULARITY) before running this drop, or run the drop and the new ADD INDEX together:",
							buildDropIndex(dialect, td.TableID, id.Before)))
					} else {
						stmts = append(stmts, buildDropIndex(dialect, td.TableID, id.Before))
					}
					stmts = append(stmts, buildCreateIndex(dialect, td.TableID, id.After))
				}
			}
			if len(td.ColumnDiffs) > 0 || len(td.IndexDiffs) > 0 {
				stmts = append(stmts, "")
			}
		}
	}
	for i, st := range stmts {
		stmts[i] = keepCommentLines(st)
	}
	return &MigrationResult{
		Statements:   stmts,
		Dialect:      dialect,
		FromSnapshot: diff.FromSnapshot.CapturedAt,
		ToSnapshot:   diff.ToSnapshot.CapturedAt,
	}
}
