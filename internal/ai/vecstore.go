package ai

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/logs"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

// Port of ai/vec-store.ts. The original used sqlite-vec's vec0 virtual table;
// here vectors are float32 blobs in schema_embedding_vectors and the KNN is a
// brute-force L2 scan — for a schema index this is a few hundred rows.

func inferColumnPurpose(col engines.ColumnInfo) string {
	n := strings.ToLower(col.Name)
	switch {
	case col.ForeignKey != nil:
		return fmt.Sprintf("References %s(%s)", col.ForeignKey.Table, col.ForeignKey.Column)
	case n == "id":
		return "Primary key, unique row identifier"
	case strings.HasSuffix(n, "_id"):
		return "Foreign key reference to related entity"
	case n == "name" || n == "title":
		return "Human-readable label or display name"
	case n == "email" || strings.HasSuffix(n, "_email"):
		return "Email address"
	case strings.Contains(n, "phone") || strings.Contains(n, "mobile") || strings.Contains(n, "telephone"):
		return "Phone number"
	case strings.Contains(n, "address") || n == "street" || n == "city" || n == "state" ||
		strings.Contains(n, "zip") || n == "country" || n == "region":
		return "Address or location component"
	case n == "price" || n == "cost" || n == "amount" || n == "total" || n == "fee" ||
		n == "salary" || n == "rate" || strings.Contains(n, "price") || strings.Contains(n, "amount"):
		return "Monetary value"
	case n == "created_at" || n == "updated_at" || n == "deleted_at" || strings.Contains(n, "date") ||
		strings.Contains(n, "timestamp") || n == "created_date" || n == "modified_date":
		return "Timestamp or date value"
	case n == "status" || strings.HasSuffix(n, "_status") || n == "state":
		return "Current status or state of the record"
	case n == "type" || n == "category" || n == "kind" || strings.HasSuffix(n, "_type") || strings.HasSuffix(n, "_category"):
		return "Classification or category label"
	case n == "description" || n == "desc" || n == "comment" || n == "notes" || n == "note" || strings.HasSuffix(n, "_description"):
		return "Detailed textual description or notes"
	case strings.Contains(n, "url") || strings.Contains(n, "link") || n == "website" || n == "web":
		return "URL or web link"
	case n == "count" || n == "quantity" || n == "qty" || strings.HasSuffix(n, "_count") || strings.HasSuffix(n, "_quantity"):
		return "Numeric count or quantity"
	case n == "active" || n == "enabled" || n == "disabled" || strings.HasPrefix(n, "is_") ||
		strings.HasPrefix(n, "has_") || strings.HasSuffix(n, "_flag"):
		return "Boolean indicator or flag"
	case strings.Contains(n, "password") || n == "pwd" || n == "secret":
		return "Sensitive credential (handle with care)"
	case n == "token" || strings.HasSuffix(n, "_token"):
		return "Authentication or session token"
	case n == "slug" || strings.HasSuffix(n, "_slug"):
		return "URL-friendly unique identifier"
	case n == "code" || strings.HasSuffix(n, "_code"):
		return "Short code or enumerated value"
	}
	return col.Type
}

func inferTablePurpose(table engines.TableInfo, columns []engines.ColumnInfo) string {
	name := strings.ReplaceAll(strings.ToLower(table.Name), "_", " ")
	fkCount := 0
	for _, c := range columns {
		if c.ForeignKey != nil {
			fkCount++
		}
	}
	if fkCount >= 2 && len(columns) <= 6 {
		return "Junction or association table linking multiple related entities"
	}
	if strings.HasSuffix(name, "s") {
		return "Stores " + name[:len(name)-1] + " records"
	}
	return "Contains " + name + " data"
}

// buildTableDdl mirrors vec-store.ts's own copy — note it deliberately omits
// the schema qualifier on the index line, unlike schema-context's renderer.
func buildTableDdl(table engines.TableInfo, columns []engines.ColumnInfo, indexes []engines.IndexInfo) string {
	var lines []string
	name := table.Name
	if table.Schema != "" {
		name = table.Schema + "." + table.Name
	}
	lines = append(lines, fmt.Sprintf("CREATE TABLE %s (", name))
	colLines := make([]string, 0, len(columns))
	for _, col := range columns {
		parts := []string{fmt.Sprintf("  %s %s", col.Name, col.Type)}
		if !col.Nullable {
			parts = append(parts, "NOT NULL")
		}
		if col.Default != nil {
			parts = append(parts, "DEFAULT "+*col.Default)
		}
		if col.PrimaryKey {
			parts = append(parts, "PRIMARY KEY")
		}
		if col.ForeignKey != nil {
			parts = append(parts, fmt.Sprintf("REFERENCES %s(%s)", col.ForeignKey.Table, col.ForeignKey.Column))
		}
		colLines = append(colLines, strings.Join(parts, " "))
	}
	lines = append(lines, strings.Join(colLines, ",\n"), ");")
	for _, idx := range indexes {
		if idx.Primary {
			continue
		}
		unique := ""
		if idx.Unique {
			unique = "UNIQUE "
		}
		lines = append(lines, fmt.Sprintf("CREATE %sINDEX %s ON %s (%s);", unique, idx.Name, table.Name, strings.Join(idx.Columns, ", ")))
	}
	return strings.Join(lines, "\n")
}

func buildEnrichedText(table engines.TableInfo, columns []engines.ColumnInfo, indexes []engines.IndexInfo) string {
	fullName := table.Name
	if table.Schema != "" {
		fullName = table.Schema + "." + table.Name
	}
	var lines []string
	lines = append(lines, "Table: "+fullName)
	lines = append(lines, "Purpose: "+inferTablePurpose(table, columns))
	lines = append(lines, "", "Columns:")
	for _, col := range columns {
		lines = append(lines, fmt.Sprintf("- %s (%s): %s", col.Name, col.Type, inferColumnPurpose(col)))
	}
	lines = append(lines, "", "DDL:", buildTableDdl(table, columns, indexes))
	return strings.Join(lines, "\n")
}

func computeTableHash(table engines.TableInfo, columns []engines.ColumnInfo, indexes []engines.IndexInfo) string {
	h := sha256.New()
	h.Write([]byte(table.Schema))
	h.Write([]byte(table.Name))
	for _, col := range columns {
		h.Write([]byte(col.Name))
		h.Write([]byte(col.Type))
		if col.Nullable {
			h.Write([]byte{'1'})
		} else {
			h.Write([]byte{'0'})
		}
		if col.Default != nil {
			h.Write([]byte(*col.Default))
		}
		if col.PrimaryKey {
			h.Write([]byte{'1'})
		} else {
			h.Write([]byte{'0'})
		}
		if col.ForeignKey != nil {
			h.Write([]byte(col.ForeignKey.Table + "." + col.ForeignKey.Column))
		}
		h.Write([]byte{0})
	}
	for _, idx := range indexes {
		h.Write([]byte(idx.Name))
		h.Write([]byte(strings.Join(idx.Columns, ",")))
		if idx.Unique {
			h.Write([]byte{'1'})
		} else {
			h.Write([]byte{'0'})
		}
		if idx.Primary {
			h.Write([]byte{'1'})
		} else {
			h.Write([]byte{'0'})
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func floatsToBlob(vec []float64) []byte {
	blob := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(blob[i*4:], math.Float32bits(float32(v)))
	}
	return blob
}

func blobToFloats(blob []byte) []float64 {
	vec := make([]float64, len(blob)/4)
	for i := range vec {
		vec[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4:])))
	}
	return vec
}

// l2Distance matches sqlite-vec's default `<=>` operator.
func l2Distance(a, b []float64) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var sum float64
	for i := 0; i < n; i++ {
		d := a[i] - b[i]
		sum += d * d
	}
	return math.Sqrt(sum)
}

func deleteOrphanedRows(s *store.Store, connectionID string, validTableIDs map[string]bool) {
	ids, err := s.ListEmbeddingTableIDs(connectionID)
	if err != nil {
		return
	}
	var orphans []string
	for _, id := range ids {
		if !validTableIDs[id] {
			orphans = append(orphans, id)
		}
	}
	if err := s.DeleteEmbeddings(connectionID, orphans); err != nil {
		logs.Warn("ai-indexer", fmt.Sprintf("prune %d orphaned rows: %v", len(orphans), err))
	}
}

// Every stored vector belongs to an embedding space: the local hash, or one
// provider + model at one endpoint. Vectors from different spaces must never
// be compared, so
// the space tag is stored after the table hash ("<hash>|<tag>"). A change of
// space makes every row of the connection stale, and only that connection's
// rows are re-embedded.

// remoteSpaceTag names a remote space. A custom Base URL can serve another
// model under the same name (an OpenAI-compatible gateway or local server),
// so it is part of the space, as a short hash so no credential in the URL is
// stored. The default endpoint keeps the plain tag.
func remoteSpaceTag(provider, model, baseURL string) string {
	tag := "remote:" + provider + ":" + model
	if u := strings.TrimRight(strings.TrimSpace(baseURL), "/"); u != "" {
		sum := sha256.Sum256([]byte(u))
		tag += "@" + hex.EncodeToString(sum[:6])
	}
	return tag
}

func storedHash(tableHash, tag string) string { return tableHash + "|" + tag }

func spaceOf(stored string) string {
	_, tag, ok := strings.Cut(stored, "|")
	if !ok {
		return ""
	}
	return tag
}

// connectionSpace returns the single space all of a connection's rows share,
// or "" when there are none or they disagree (rows from before space tags).
func connectionSpace(s *store.Store, connectionID string) (string, error) {
	refs, err := s.ListEmbeddingRefs(connectionID)
	if err != nil {
		return "", err
	}
	space := ""
	for i, r := range refs {
		tag := spaceOf(r.Hash)
		if tag == "" || (i > 0 && tag != space) {
			return "", nil
		}
		space = tag
	}
	return space, nil
}

// embeddingBatchSize is how many texts go in one /embeddings request. It
// keeps a request well under provider input limits (OpenAI allows 2048
// inputs and 300k tokens) for schema texts of a few hundred tokens each.
const embeddingBatchSize = 64

// remoteEmbedBatch embeds one batch in a single request. A server that
// rejects array input is retried one string per request, also for a batch of
// one, so batching never turns a working provider into a local-hash fallback.
func remoteEmbedBatch(ctx context.Context, provider string, config ProviderConfig, texts []string, model string) ([][]float64, error) {
	vectors, err := RemoteEmbeddings(ctx, provider, config, texts, model)
	if err == nil || ctx.Err() != nil {
		return vectors, err
	}
	logs.Debug("ai-indexer", fmt.Sprintf("%s/%s batch embedding failed (%v); retrying one text per request", provider, model, err))
	vectors = make([][]float64, 0, len(texts))
	for _, text := range texts {
		vec, err := RemoteEmbedding(ctx, provider, config, text, model)
		if err != nil {
			return nil, err
		}
		vectors = append(vectors, vec)
	}
	return vectors, nil
}

// embedTexts embeds texts in one space. It uses the provider's remote model
// when it has one and every call succeeds with the same dimension; otherwise
// it uses the local hash for all texts, so a batch never mixes spaces.
func embedTexts(ctx context.Context, provider string, config ProviderConfig, texts []string) ([][]float64, string) {
	if model := DefaultEmbeddingModel(provider); model != "" {
		vectors := make([][]float64, 0, len(texts))
		var failure error
		for start := 0; start < len(texts) && failure == nil; start += embeddingBatchSize {
			end := min(start+embeddingBatchSize, len(texts))
			batch, err := remoteEmbedBatch(ctx, provider, config, texts[start:end], model)
			if err != nil {
				failure = err
				break
			}
			for _, vec := range batch {
				if len(vectors) > 0 && len(vec) != len(vectors[0]) {
					failure = fmt.Errorf("dimension changed from %d to %d", len(vectors[0]), len(vec))
					break
				}
				vectors = append(vectors, vec)
			}
		}
		if failure == nil {
			return vectors, remoteSpaceTag(provider, model, config.BaseURL)
		}
		logs.Warn("ai-indexer", fmt.Sprintf("%s/%s embeddings failed: %v; indexing with the local hash embedding", provider, model, failure))
	}
	vectors := make([][]float64, len(texts))
	for i, text := range texts {
		vectors[i] = localEmbedding(text)
	}
	return vectors, localEmbeddingTag
}

// BuildSchemaIndex embeds changed tables for a connection; returns the count
// of (re)embedded tables. Unchanged tables are skipped by hash, orphaned rows
// are pruned, and all of a connection's vectors stay in one embedding space.
// Schema metadata is read with describeSchemas (a few queries per schema on
// adapters that support it). New and changed rows commit in one
// transaction; orphan pruning commits in its own transaction afterwards.
func BuildSchemaIndex(ctx context.Context, s *store.Store, adapter engines.SQLAdapter, connectionID, provider string, config ProviderConfig, force bool) (int, error) {
	tables, err := describeSchemas(ctx, adapter)
	if err != nil {
		return 0, err
	}
	type item struct {
		tableID  string
		enriched string
		hash     string
	}
	items := make([]item, 0, len(tables))
	for _, t := range tables {
		items = append(items, item{
			tableID:  t.Table.ID,
			enriched: buildEnrichedText(t.Table, t.Columns, t.Indexes),
			hash:     computeTableHash(t.Table, t.Columns, t.Indexes),
		})
	}
	if len(items) == 0 {
		return 0, nil
	}

	existing := map[string]string{}
	if !force {
		refs, err := s.ListEmbeddingRefs(connectionID)
		if err != nil {
			return 0, err
		}
		for _, r := range refs {
			existing[r.TableID] = r.Hash
		}
	}
	stale := func(tag string) []item {
		var out []item
		for _, it := range items {
			if force || existing[it.tableID] != storedHash(it.hash, tag) {
				out = append(out, it)
			}
		}
		return out
	}

	valid := map[string]bool{}
	for _, it := range items {
		valid[it.tableID] = true
	}

	target := localEmbeddingTag
	if model := DefaultEmbeddingModel(provider); model != "" {
		target = remoteSpaceTag(provider, model, config.BaseURL)
	}
	toEmbed := stale(target)
	if len(toEmbed) == 0 {
		deleteOrphanedRows(s, connectionID, valid)
		return 0, nil
	}

	texts := make([]string, len(toEmbed))
	for i, it := range toEmbed {
		texts[i] = it.enriched
	}
	vectors, tag := embedTexts(ctx, provider, config, texts)
	if err := ctx.Err(); err != nil {
		// A cancelled or timed-out run is not a remote failure; keep the
		// stored space as it is.
		return 0, err
	}
	if tag == target && len(vectors) > 0 && len(toEmbed) < len(items) {
		// The model behind the same space can change its dimension. Kept
		// rows of another dimension would drop out of every search, so the
		// whole connection is embedded again.
		redo := make(map[string]bool, len(toEmbed))
		for _, it := range toEmbed {
			redo[it.tableID] = true
		}
		if dim, ok := keptDimensionMismatch(s, connectionID, redo, len(vectors[0])); ok {
			logs.Info("ai-indexer", fmt.Sprintf("embedding dimension changed from %d to %d; re-embedding all tables of the connection", dim, len(vectors[0])))
			toEmbed = items
			texts = texts[:0]
			for _, it := range toEmbed {
				texts = append(texts, it.enriched)
			}
			vectors, tag = embedTexts(ctx, provider, config, texts)
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
	}
	if tag != target {
		// Remote embedding failed: move the whole connection to the local
		// space, including tables whose remote vectors were still current.
		toEmbed = stale(tag)
		texts = texts[:0]
		for _, it := range toEmbed {
			texts = append(texts, it.enriched)
		}
		vectors, _ = embedTexts(ctx, "", config, texts)
	}

	writes := make([]store.EmbeddingWrite, len(toEmbed))
	for i, it := range toEmbed {
		writes[i] = store.EmbeddingWrite{
			TableID: it.tableID,
			DDL:     it.enriched,
			Hash:    storedHash(it.hash, tag),
			Vector:  floatsToBlob(vectors[i]),
		}
	}
	if err := s.ReplaceEmbeddings(connectionID, writes); err != nil {
		return 0, err
	}

	if !force {
		deleteOrphanedRows(s, connectionID, valid)
	}
	return len(toEmbed), nil
}

// keptDimensionMismatch reports the dimension of a stored vector that this
// build keeps (a table not in redo) and that differs from dim, if any. Every
// kept row is checked, since one row of another size is enough to break the
// search for the whole connection.
func keptDimensionMismatch(s *store.Store, connectionID string, redo map[string]bool, dim int) (int, bool) {
	rows, err := s.ListEmbeddingVectors(connectionID)
	if err != nil {
		return 0, false
	}
	for _, r := range rows {
		if n := len(blobToFloats(r.Blob)); !redo[r.TableID] && n != dim {
			return n, true
		}
	}
	return 0, false
}

// SchemaSearchHit is one ranked table.
type SchemaSearchHit struct {
	TableID string  `json:"tableId"`
	DDL     string  `json:"ddl"`
	Score   float64 `json:"score"`
}

// embedQuery embeds query in the given space. It returns nil when that space
// cannot be reached now (another provider, or the remote call failed), since
// a vector from another space would rank tables at random.
func embedQuery(ctx context.Context, space, provider string, config ProviderConfig, query string) []float64 {
	if space == localEmbeddingTag {
		return localEmbedding(query)
	}
	model := DefaultEmbeddingModel(provider)
	if model == "" || space != remoteSpaceTag(provider, model, config.BaseURL) {
		return nil
	}
	vec, err := RemoteEmbedding(ctx, provider, config, query, model)
	if err != nil {
		logs.Warn("ai-embeddings", fmt.Sprintf("%s/%s query embedding failed: %v", provider, model, err))
		return nil
	}
	return vec
}

// SearchRelevantSchema embeds the query in the same space as the stored
// vectors and returns the top-K nearest tables. It returns no hits when the
// query cannot be embedded in that space; callers then use the full schema.
// ErrIndexDimension means the stored vectors are not the size the provider
// now returns, as when a model is replaced under the same name. A build of an
// unchanged schema embeds nothing and so cannot notice; the caller rebuilds
// the whole index. (Why)
var ErrIndexDimension = errors.New("stored schema vectors do not match the embedding size")

func SearchRelevantSchema(ctx context.Context, s *store.Store, connectionID, query, provider string, config ProviderConfig, topK int) ([]SchemaSearchHit, error) {
	space, err := connectionSpace(s, connectionID)
	if err != nil || space == "" {
		return nil, err
	}
	queryVec := embedQuery(ctx, space, provider, config, query)
	if queryVec == nil {
		return nil, nil
	}
	rows, err := s.ListEmbeddingVectors(connectionID)
	if err != nil {
		return nil, err
	}
	type hit struct {
		SchemaSearchHit
		dist float64
	}
	hits := make([]hit, 0, len(rows))
	for _, r := range rows {
		vec := blobToFloats(r.Blob)
		if len(vec) != len(queryVec) {
			continue
		}
		d := l2Distance(queryVec, vec)
		hits = append(hits, hit{SchemaSearchHit{TableID: r.TableID, DDL: r.DDL, Score: 1 - d}, d})
	}
	if len(hits) == 0 && len(rows) > 0 {
		return nil, ErrIndexDimension
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].dist < hits[j].dist })
	if len(hits) > topK {
		hits = hits[:topK]
	}
	out := make([]SchemaSearchHit, len(hits))
	for i, h := range hits {
		out[i] = h.SchemaSearchHit
	}
	return out, nil
}
