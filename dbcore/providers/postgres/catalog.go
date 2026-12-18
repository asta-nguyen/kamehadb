package postgres

import (
	"context"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

// Schema metadata is read from pg_catalog rather than information_schema.
// The information_schema constraint views (table_constraints,
// key_column_usage, constraint_column_usage) are planned so badly that a
// 100-table schema with foreign keys took minutes to complete; the catalog
// joins below return the same rows in milliseconds. (Why)
//
// The column query reproduces information_schema.columns exactly: the same
// data_type text (including 'ARRAY' and 'USER-DEFINED'), the same
// is_nullable rule for NOT NULL domains, column_default hidden for generated
// columns, and the same per-column privilege filter. Primary and foreign keys
// come from pg_constraint, pairing conkey[i] with confkey[i], so a composite
// foreign key maps each column to its own referenced column. When a column
// belongs to several foreign keys, the one with the first constraint name is
// reported. A foreign key is only reported when the user can see the
// referenced table (the information_schema.tables rule), so autocomplete and
// the AI index never name a table the user has no access to. (Why)
const pgCatalogColumnsSQL = `SELECT
	c.relname AS table_name,
	n.nspname AS table_schema,
	a.attname AS column_name,
	CASE
		WHEN t.typtype = 'd' THEN
			CASE
				WHEN bt.typelem <> 0 AND bt.typlen = -1 THEN 'ARRAY'
				WHEN nbt.nspname = 'pg_catalog' THEN pg_catalog.format_type(t.typbasetype, NULL)
				ELSE 'USER-DEFINED'
			END
		ELSE
			CASE
				WHEN t.typelem <> 0 AND t.typlen = -1 THEN 'ARRAY'
				WHEN nt.nspname = 'pg_catalog' THEN pg_catalog.format_type(a.atttypid, NULL)
				ELSE 'USER-DEFINED'
			END
	END AS data_type,
	NOT (a.attnotnull OR (t.typtype = 'd' AND t.typnotnull)) AS nullable,
	CASE WHEN a.attgenerated = '' THEN pg_catalog.pg_get_expr(ad.adbin, ad.adrelid) END AS column_default,
	EXISTS (
		SELECT 1 FROM pg_catalog.pg_constraint pk
		WHERE pk.conrelid = c.oid AND pk.contype = 'p' AND a.attnum = ANY (pk.conkey)
	) AS primary_key,
	fk.ref_table,
	fk.ref_column,
	fk.ref_table_schema,
	t.typname = 'vector' AS is_vector,
	CASE WHEN t.typname = 'vector'
		THEN pg_catalog.format_type(a.atttypid, a.atttypmod)
	END AS vector_type,
	CASE WHEN t.typname = 'vector'
		THEN a.atttypmod
	END AS vector_dimensions
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
JOIN pg_catalog.pg_namespace nt ON nt.oid = t.typnamespace
LEFT JOIN (pg_catalog.pg_type bt JOIN pg_catalog.pg_namespace nbt ON nbt.oid = bt.typnamespace)
	ON t.typtype = 'd' AND t.typbasetype = bt.oid
LEFT JOIN pg_catalog.pg_attrdef ad ON ad.adrelid = c.oid AND ad.adnum = a.attnum
LEFT JOIN LATERAL (
	SELECT rc.relname AS ref_table, ra.attname AS ref_column, rn.nspname AS ref_table_schema
	FROM pg_catalog.pg_constraint con
	CROSS JOIN LATERAL unnest(con.conkey, con.confkey) AS k(attnum, refnum)
	JOIN pg_catalog.pg_class rc ON rc.oid = con.confrelid
	JOIN pg_catalog.pg_namespace rn ON rn.oid = rc.relnamespace
	JOIN pg_catalog.pg_attribute ra ON ra.attrelid = con.confrelid AND ra.attnum = k.refnum
	WHERE con.conrelid = c.oid AND con.contype = 'f' AND k.attnum = a.attnum
		AND (pg_catalog.pg_has_role(rc.relowner, 'USAGE')
			OR pg_catalog.has_table_privilege(rc.oid, 'SELECT, INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER')
			OR pg_catalog.has_any_column_privilege(rc.oid, 'SELECT, INSERT, UPDATE, REFERENCES'))
	ORDER BY con.conname
	LIMIT 1
) fk ON true
WHERE n.nspname = $1
	AND c.relkind::text = ANY ($2::text[])
	AND NOT pg_catalog.pg_is_other_temp_schema(n.oid)
	AND (pg_catalog.pg_has_role(c.relowner, 'USAGE')
		OR pg_catalog.has_column_privilege(c.oid, a.attnum, 'SELECT, INSERT, UPDATE, REFERENCES'))
ORDER BY c.relname, a.attnum`

// Column indexes in pgCatalogColumnsSQL rows.
const (
	catTable = iota
	catSchema
	catColumn
	catDataType
	catNullable
	catDefault
	catPrimaryKey
	catRefTable
	catRefColumn
	catRefSchema
	catIsVector
	catVectorType
	catVectorDims
)

// Relation kinds: information_schema reports 'r' and 'p' as BASE TABLE and
// 'v' as VIEW.
var (
	pgBaseTableKinds    = []string{"r", "p"}
	pgTableAndViewKinds = []string{"r", "p", "v"}
	pgCatalogIndexesSQL = `SELECT
		t.relname AS table_name,
		i.relname AS name,
		a.attname AS column_name,
		ix.indisunique AS unique,
		ix.indisprimary AS primary,
		am.amname AS method
	FROM pg_catalog.pg_index ix
	JOIN pg_catalog.pg_class i ON i.oid = ix.indexrelid
	JOIN pg_catalog.pg_class t ON t.oid = ix.indrelid
	JOIN pg_catalog.pg_attribute a ON a.attrelid = t.oid AND a.attnum = ANY(ix.indkey)
	JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace
	JOIN pg_catalog.pg_am am ON am.oid = i.relam
	WHERE n.nspname = $1
	ORDER BY t.relname, i.relname, array_position(ix.indkey::int2[], a.attnum)`
)

// catalogColumn converts one pgCatalogColumnsSQL row. withVector reports
// pgvector columns the way GetTableColumns does (formatted type, dimensions);
// without it the type is the plain information_schema data_type that
// GetCompletions has always returned.
func catalogColumn(r []any, withVector bool) engines.ColumnInfo {
	col := engines.ColumnInfo{
		Name:       str(r, catColumn),
		Type:       str(r, catDataType),
		Nullable:   boolv(r, catNullable),
		Default:    strP(r, catDefault),
		PrimaryKey: boolv(r, catPrimaryKey),
		ForeignKey: fkRef(r, catRefTable, catRefColumn, catRefSchema),
	}
	if withVector && boolv(r, catIsVector) {
		col.Type = str(r, catVectorType)
		col.IsVector = true
		col.VectorDimensions = int64P(r, catVectorDims)
	}
	return col
}

// GetCompletions returns every base table of one schema with its columns, in
// one catalog query.
func (a *Adapter) GetCompletions(ctx context.Context, schema *string) ([]engines.TableCompletions, error) {
	s := "public"
	if schema != nil && *schema != "" {
		s = *schema
	}
	res, err := a.collect(ctx, pgCatalogColumnsSQL, []any{s, pgBaseTableKinds}, 0)
	if err != nil {
		return nil, err
	}
	tableIdx := map[string]int{}
	var out []engines.TableCompletions
	for _, r := range res.rows {
		name := str(r, catTable)
		idx, ok := tableIdx[name]
		if !ok {
			idx = len(out)
			tableIdx[name] = idx
			out = append(out, engines.TableCompletions{Name: name, Schema: str(r, catSchema)})
		}
		out[idx].Columns = append(out[idx].Columns, catalogColumn(r, false))
	}
	return out, nil
}

// DescribeSchema returns every table and view that ListTables lists for one
// schema, each with its columns and indexes, in three queries in total
// instead of two per table. Columns and indexes match GetTableColumns and
// GetTableIndexes, except that each column of a composite foreign key is
// paired with its own referenced column. An empty schema means public, as in
// ListTables.
func (a *Adapter) DescribeSchema(ctx context.Context, schema string) ([]engines.TableDescription, error) {
	if schema == "" {
		schema = "public"
	}
	tables, err := a.ListTables(ctx, &schema)
	if err != nil {
		return nil, err
	}
	if len(tables) == 0 {
		return []engines.TableDescription{}, nil
	}
	colRes, err := a.collect(ctx, pgCatalogColumnsSQL, []any{schema, pgTableAndViewKinds}, 0)
	if err != nil {
		return nil, err
	}
	idxRes, err := a.collect(ctx, pgCatalogIndexesSQL, []any{schema}, 0)
	if err != nil {
		return nil, err
	}

	columns := map[string][]engines.ColumnInfo{}
	for _, r := range colRes.rows {
		name := str(r, catTable)
		columns[name] = append(columns[name], catalogColumn(r, true))
	}
	indexes := map[string][]engines.IndexInfo{}
	for _, r := range idxRes.rows {
		table, name := str(r, 0), str(r, 1)
		list := indexes[table]
		if n := len(list); n > 0 && list[n-1].Name == name {
			list[n-1].Columns = append(list[n-1].Columns, str(r, 2))
		} else {
			list = append(list, engines.IndexInfo{
				Name:    name,
				Columns: []string{str(r, 2)},
				Unique:  boolv(r, 3),
				Primary: boolv(r, 4),
				Method:  str(r, 5),
			})
		}
		indexes[table] = list
	}

	out := make([]engines.TableDescription, len(tables))
	for i, t := range tables {
		cols := columns[t.Name]
		if cols == nil {
			cols = []engines.ColumnInfo{}
		}
		out[i] = engines.TableDescription{Table: t, Columns: cols, Indexes: indexes[t.Name]}
	}
	return out, nil
}
