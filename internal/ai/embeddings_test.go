package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

// fakeEmbedServer serves /embeddings with a fixed-size vector per input and
// records the models it was asked for and the input count of each request.
// fail makes every call return 500; noArrays rejects array input the way an
// older server would.
type fakeEmbedServer struct {
	mu       sync.Mutex
	models   []string
	inputs   []int
	dims     int
	fail     bool
	noArrays bool
}

func (f *fakeEmbedServer) start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string          `json:"model"`
			Input json.RawMessage `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := 1
		var list []string
		isArray := json.Unmarshal(body.Input, &list) == nil
		if isArray {
			n = len(list)
		}
		f.mu.Lock()
		f.models = append(f.models, body.Model)
		f.inputs = append(f.inputs, n)
		fail, dims, noArrays := f.fail, f.dims, f.noArrays
		f.mu.Unlock()
		if r.URL.Path != "/embeddings" || fail {
			http.Error(w, "model not found", http.StatusInternalServerError)
			return
		}
		if isArray && noArrays {
			http.Error(w, "input must be a string", http.StatusBadRequest)
			return
		}
		data := make([]any, n)
		// Answer in reverse order with explicit indexes, so callers must
		// place vectors by index rather than by position.
		for i := n - 1; i >= 0; i-- {
			vec := make([]float64, dims)
			vec[0] = float64(i + 1)
			data[n-1-i] = map[string]any{"index": i, "embedding": vec}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeEmbedServer) set(dims int, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dims, f.fail = dims, fail
}

func TestDefaultEmbeddingModelIsNotChatModel(t *testing.T) {
	for provider, want := range map[string]string{
		"openai":       "text-embedding-3-small",
		"gemini":       "gemini-embedding-001",
		"ollama-local": "nomic-embed-text",
		"9router":      "nomic-embed-text",
		"deepseek":     "",
	} {
		if got := DefaultEmbeddingModel(provider); got != want {
			t.Errorf("%s: got %q want %q", provider, got, want)
		}
	}
}

func TestCreateEmbeddingUsesEmbeddingModel(t *testing.T) {
	f := &fakeEmbedServer{dims: 8}
	srv := f.start(t)
	cfg := ProviderConfig{Enabled: true, Model: "gpt-4o", BaseURL: srv.URL, APIKey: "k"}
	vec := CreateEmbedding(context.Background(), "openai", cfg, "users table", "")
	if len(vec) != 8 {
		t.Fatalf("expected remote 8-dim vector, got %d", len(vec))
	}
	if len(f.models) != 1 || f.models[0] != "text-embedding-3-small" {
		t.Fatalf("sent models %v, want the embedding model, not the chat model", f.models)
	}
}

func TestCreateEmbeddingFallsBackToLocal(t *testing.T) {
	f := &fakeEmbedServer{dims: 8, fail: true}
	srv := f.start(t)
	cfg := ProviderConfig{Enabled: true, Model: "gpt-4o", BaseURL: srv.URL, APIKey: "k"}
	if vec := CreateEmbedding(context.Background(), "openai", cfg, "users", ""); len(vec) != 256 {
		t.Fatalf("expected 256-dim local fallback, got %d", len(vec))
	}
	// DeepSeek has no embeddings endpoint: no remote call at all.
	f.models = nil
	if vec := CreateEmbedding(context.Background(), "deepseek", cfg, "users", ""); len(vec) != 256 || len(f.models) != 0 {
		t.Fatalf("deepseek: dims %d, remote calls %v", len(vec), f.models)
	}
}

// fakeAdapter serves a fixed schema; only the metadata methods are used.
type fakeAdapter struct {
	engines.SQLAdapter
	tables []string
}

func (a *fakeAdapter) ListSchemas(context.Context, *string) ([]engines.SchemaInfo, error) {
	return []engines.SchemaInfo{{Name: "public"}}, nil
}

func (a *fakeAdapter) ListTables(context.Context, *string) ([]engines.TableInfo, error) {
	out := make([]engines.TableInfo, len(a.tables))
	for i, n := range a.tables {
		out[i] = engines.TableInfo{ID: "public." + n, Name: n, Schema: "public"}
	}
	return out, nil
}

func (a *fakeAdapter) GetTableColumns(context.Context, string) ([]engines.ColumnInfo, error) {
	return []engines.ColumnInfo{{Name: "id", Type: "int", PrimaryKey: true}}, nil
}

func (a *fakeAdapter) GetTableIndexes(context.Context, string) ([]engines.IndexInfo, error) {
	return nil, nil
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func vectorDims(t *testing.T, s *store.Store, connectionID string) map[string]int {
	t.Helper()
	rows, err := s.ListEmbeddingVectors(connectionID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, r := range rows {
		out[r.TableID] = len(r.Blob) / 4
	}
	return out
}

func TestBuildSchemaIndexKeepsOneSpacePerConnection(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := &fakeEmbedServer{dims: 8}
	srv := f.start(t)
	cfg := ProviderConfig{Enabled: true, Model: "gpt-4o", BaseURL: srv.URL, APIKey: "k"}

	a := &fakeAdapter{tables: []string{"users", "orders"}}
	b := &fakeAdapter{tables: []string{"items"}}
	if n, err := BuildSchemaIndex(ctx, s, a, "conn-a", "openai", cfg, false); err != nil || n != 2 {
		t.Fatalf("index a: n=%d err=%v", n, err)
	}
	if n, err := BuildSchemaIndex(ctx, s, b, "conn-b", "openai", cfg, false); err != nil || n != 1 {
		t.Fatalf("index b: n=%d err=%v", n, err)
	}

	// Unchanged schema: nothing re-embedded.
	if n, _ := BuildSchemaIndex(ctx, s, a, "conn-a", "openai", cfg, false); n != 0 {
		t.Fatalf("unchanged schema re-embedded %d tables", n)
	}

	// A new table while the provider is down: the whole connection moves to
	// the local space instead of mixing 8-dim and 256-dim vectors.
	f.set(8, true)
	a.tables = append(a.tables, "payments")
	if n, err := BuildSchemaIndex(ctx, s, a, "conn-a", "openai", cfg, false); err != nil || n != 3 {
		t.Fatalf("fallback index: n=%d err=%v", n, err)
	}
	for id, d := range vectorDims(t, s, "conn-a") {
		if d != 256 {
			t.Fatalf("conn-a %s has %d dims after fallback, want 256", id, d)
		}
	}
	// The other connection is untouched (no global wipe).
	if dims := vectorDims(t, s, "conn-b"); len(dims) != 1 || dims["public.items"] != 8 {
		t.Fatalf("conn-b vectors changed: %v", dims)
	}

	// Provider back with another dimension: connection re-embedded remotely.
	f.set(16, false)
	if n, err := BuildSchemaIndex(ctx, s, a, "conn-a", "openai", cfg, false); err != nil || n != 3 {
		t.Fatalf("recovery index: n=%d err=%v", n, err)
	}
	for id, d := range vectorDims(t, s, "conn-a") {
		if d != 16 {
			t.Fatalf("conn-a %s has %d dims after recovery, want 16", id, d)
		}
	}
}

// A new table embedded at another dimension under the same space makes the
// kept rows unsearchable, so the whole connection is embedded again.
func TestBuildSchemaIndexReembedsOnDimensionChange(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := &fakeEmbedServer{dims: 8}
	srv := f.start(t)
	cfg := ProviderConfig{Enabled: true, Model: "gpt-4o", BaseURL: srv.URL, APIKey: "k"}
	a := &fakeAdapter{tables: []string{"users", "orders"}}
	if n, err := BuildSchemaIndex(ctx, s, a, "conn-a", "openai", cfg, false); err != nil || n != 2 {
		t.Fatalf("index: n=%d err=%v", n, err)
	}
	f.set(16, false)
	a.tables = append(a.tables, "payments")
	if n, err := BuildSchemaIndex(ctx, s, a, "conn-a", "openai", cfg, false); err != nil || n != 3 {
		t.Fatalf("dimension change: n=%d err=%v, want all 3 tables re-embedded", n, err)
	}
	for id, d := range vectorDims(t, s, "conn-a") {
		if d != 16 {
			t.Fatalf("conn-a %s has %d dims, want 16", id, d)
		}
	}
}

func TestSearchRelevantSchemaStaysInSpace(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := &fakeEmbedServer{dims: 8}
	srv := f.start(t)
	cfg := ProviderConfig{Enabled: true, Model: "gpt-4o", BaseURL: srv.URL, APIKey: "k"}
	a := &fakeAdapter{tables: []string{"users", "orders"}}
	if _, err := BuildSchemaIndex(ctx, s, a, "c", "openai", cfg, false); err != nil {
		t.Fatal(err)
	}

	hits, err := SearchRelevantSchema(ctx, s, "c", "who are the users", "openai", cfg, 5)
	if err != nil || len(hits) != 2 {
		t.Fatalf("search: hits=%d err=%v", len(hits), err)
	}

	// Query embedding fails: no hits (caller falls back to full schema)
	// rather than ranking 8-dim rows against a 256-dim hash vector.
	f.set(8, true)
	if hits, err := SearchRelevantSchema(ctx, s, "c", "users", "openai", cfg, 5); err != nil || len(hits) != 0 {
		t.Fatalf("failed query embedding: hits=%d err=%v", len(hits), err)
	}

	// Rows indexed with another provider's space are not searched.
	f.set(8, false)
	if hits, _ := SearchRelevantSchema(ctx, s, "c", "users", "ollama-local", cfg, 5); len(hits) != 0 {
		t.Fatalf("cross-provider search returned %d hits", len(hits))
	}

	// Local-space connection (DeepSeek) searches with the local hash.
	if _, err := BuildSchemaIndex(ctx, s, a, "d", "deepseek", cfg, false); err != nil {
		t.Fatal(err)
	}
	if hits, err := SearchRelevantSchema(ctx, s, "d", "users", "deepseek", cfg, 1); err != nil || len(hits) != 1 || hits[0].TableID != "public.users" {
		t.Fatalf("local search: %+v err=%v", hits, err)
	}
}

// A cancelled run must not be mistaken for a remote failure and move the
// connection to the local space.
func TestBuildSchemaIndexCancelKeepsSpace(t *testing.T) {
	s := openStore(t)
	f := &fakeEmbedServer{dims: 8}
	srv := f.start(t)
	cfg := ProviderConfig{Enabled: true, Model: "gpt-4o", BaseURL: srv.URL, APIKey: "k"}
	a := &fakeAdapter{tables: []string{"users"}}
	if _, err := BuildSchemaIndex(context.Background(), s, a, "conn-a", "openai", cfg, false); err != nil {
		t.Fatal(err)
	}
	a.tables = append(a.tables, "orders")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := BuildSchemaIndex(ctx, s, a, "conn-a", "openai", cfg, false); err == nil {
		t.Fatal("cancelled index reported success")
	}
	for id, d := range vectorDims(t, s, "conn-a") {
		if d != 8 {
			t.Fatalf("%s moved to %d dims after a cancelled run", id, d)
		}
	}
}

// Index runs send texts in batches, place each vector by its reported index,
// and fall back to one text per request when a server rejects array input.
func TestEmbedTextsBatches(t *testing.T) {
	ctx := context.Background()
	f := &fakeEmbedServer{dims: 4}
	srv := f.start(t)
	cfg := ProviderConfig{Enabled: true, Model: "gpt-4o", BaseURL: srv.URL, APIKey: "k"}
	texts := make([]string, embeddingBatchSize+6)
	for i := range texts {
		texts[i] = fmt.Sprintf("table %d", i)
	}

	vectors, tag := embedTexts(ctx, "openai", cfg, texts)
	if tag != remoteSpaceTag("openai", "text-embedding-3-small", srv.URL) || len(vectors) != len(texts) {
		t.Fatalf("tag %q, %d vectors", tag, len(vectors))
	}
	if want := []int{embeddingBatchSize, 6}; !slices.Equal(f.inputs, want) {
		t.Fatalf("request input counts %v, want %v", f.inputs, want)
	}
	// The fake server encodes the input position in vec[0].
	if vectors[0][0] != 1 || vectors[embeddingBatchSize-1][0] != embeddingBatchSize || vectors[embeddingBatchSize][0] != 1 {
		t.Fatalf("vectors out of order: %v %v %v", vectors[0][0], vectors[embeddingBatchSize-1][0], vectors[embeddingBatchSize][0])
	}

	f.mu.Lock()
	f.inputs, f.noArrays = nil, true
	f.mu.Unlock()
	vectors, tag = embedTexts(ctx, "openai", cfg, texts[:3])
	if tag != remoteSpaceTag("openai", "text-embedding-3-small", srv.URL) || len(vectors) != 3 {
		t.Fatalf("single-input fallback: tag %q, %d vectors", tag, len(vectors))
	}
	if want := []int{3, 1, 1, 1}; !slices.Equal(f.inputs, want) {
		t.Fatalf("fallback request input counts %v, want %v", f.inputs, want)
	}

	// A batch of one that the server rejects as an array is retried as a
	// string instead of falling back to the local hash.
	f.mu.Lock()
	f.inputs = nil
	f.mu.Unlock()
	vectors, tag = embedTexts(ctx, "openai", cfg, texts[:1])
	if tag != remoteSpaceTag("openai", "text-embedding-3-small", srv.URL) || len(vectors) != 1 {
		t.Fatalf("single-text fallback: tag %q, %d vectors", tag, len(vectors))
	}
	if want := []int{1, 1}; !slices.Equal(f.inputs, want) {
		t.Fatalf("single-text request input counts %v, want %v", f.inputs, want)
	}
}

// Another Base URL may serve another model under the same name, so it is
// another space; the default endpoint keeps the plain tag, and no part of the
// URL is stored as is.
func TestRemoteSpaceTagIncludesEndpoint(t *testing.T) {
	plain := remoteSpaceTag("openai", "text-embedding-3-small", "")
	if plain != "remote:openai:text-embedding-3-small" {
		t.Fatalf("default endpoint tag = %q", plain)
	}
	a := remoteSpaceTag("openai", "text-embedding-3-small", "http://localhost:1234/v1")
	b := remoteSpaceTag("openai", "text-embedding-3-small", "https://gateway.example/v1?key=secret")
	if a == plain || b == plain || a == b {
		t.Fatalf("endpoints share a space: %q %q %q", plain, a, b)
	}
	if a != remoteSpaceTag("openai", "text-embedding-3-small", " http://localhost:1234/v1/ ") {
		t.Fatal("a trailing slash or spaces changed the space")
	}
	if strings.Contains(b, "secret") || strings.Contains(b, "gateway") {
		t.Fatalf("tag stores the URL: %q", b)
	}
}

// describedAdapter answers DescribeSchema, so index and context builds must
// not fall back to per-table queries.
type describedAdapter struct {
	fakeAdapter
	perTable int
}

func (a *describedAdapter) GetTableColumns(ctx context.Context, id string) ([]engines.ColumnInfo, error) {
	a.perTable++
	return a.fakeAdapter.GetTableColumns(ctx, id)
}

func (a *describedAdapter) GetTableIndexes(ctx context.Context, id string) ([]engines.IndexInfo, error) {
	a.perTable++
	return a.fakeAdapter.GetTableIndexes(ctx, id)
}

func (a *describedAdapter) DescribeSchema(ctx context.Context, schema string) ([]engines.TableDescription, error) {
	tables, _ := a.ListTables(ctx, &schema)
	out := make([]engines.TableDescription, len(tables))
	for i, t := range tables {
		cols, _ := a.fakeAdapter.GetTableColumns(ctx, t.ID)
		out[i] = engines.TableDescription{Table: t, Columns: cols}
	}
	return out, nil
}

func TestSchemaReadsUseDescribeSchema(t *testing.T) {
	ctx := context.Background()
	described := &describedAdapter{fakeAdapter: fakeAdapter{tables: []string{"users", "orders"}}}
	plain := &fakeAdapter{tables: []string{"users", "orders"}}

	got, err := BuildSchemaContext(ctx, described)
	if err != nil {
		t.Fatal(err)
	}
	want, err := BuildSchemaContext(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	if got != want || !strings.Contains(got, "CREATE TABLE public.users") {
		t.Fatalf("describe path renders\n%s\nper-table path renders\n%s", got, want)
	}

	s := openStore(t)
	if n, err := BuildSchemaIndex(ctx, s, described, "c", "deepseek", ProviderConfig{}, false); err != nil || n != 2 {
		t.Fatalf("index: n=%d err=%v", n, err)
	}
	if described.perTable != 0 {
		t.Fatalf("%d per-table metadata calls despite DescribeSchema", described.perTable)
	}
	// The same schema read per table hashes identically: nothing re-embedded.
	if n, err := BuildSchemaIndex(ctx, s, plain, "c", "deepseek", ProviderConfig{}, false); err != nil || n != 0 {
		t.Fatalf("per-table rebuild: n=%d err=%v", n, err)
	}
	// A dropped table is pruned in the same run.
	plain.tables = plain.tables[:1]
	if _, err := BuildSchemaIndex(ctx, s, plain, "c", "deepseek", ProviderConfig{}, false); err != nil {
		t.Fatal(err)
	}
	if ids, _ := s.ListEmbeddingTableIDs("c"); len(ids) != 1 || ids[0] != "public.users" {
		t.Fatalf("after drop: %v", ids)
	}
	if dims := vectorDims(t, s, "c"); len(dims) != 1 {
		t.Fatalf("vectors after drop: %v", dims)
	}
}

// A model replaced under the same name returns vectors of another size. An
// unchanged schema embeds nothing, so search reports it for a full rebuild.
func TestSearchRelevantSchemaReportsSizeMismatch(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := &fakeEmbedServer{dims: 8}
	srv := f.start(t)
	cfg := ProviderConfig{Enabled: true, Model: "gpt-4o", BaseURL: srv.URL, APIKey: "k"}
	a := &fakeAdapter{tables: []string{"users"}}
	if _, err := BuildSchemaIndex(ctx, s, a, "c", "openai", cfg, false); err != nil {
		t.Fatal(err)
	}
	f.set(16, false)
	if _, err := SearchRelevantSchema(ctx, s, "c", "users", "openai", cfg, 5); !errors.Is(err, ErrIndexDimension) {
		t.Fatalf("err = %v, want ErrIndexDimension", err)
	}
	if n, err := BuildSchemaIndex(ctx, s, a, "c", "openai", cfg, true); err != nil || n != 1 {
		t.Fatalf("forced rebuild: n=%d err=%v", n, err)
	}
	if hits, err := SearchRelevantSchema(ctx, s, "c", "users", "openai", cfg, 5); err != nil || len(hits) != 1 {
		t.Fatalf("after rebuild: hits=%d err=%v", len(hits), err)
	}
}
