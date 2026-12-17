package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

// fakeEmbedServer serves /embeddings with a fixed-size vector and records the
// models it was asked for. fail makes every call return 500.
type fakeEmbedServer struct {
	mu     sync.Mutex
	models []string
	dims   int
	fail   bool
}

func (f *fakeEmbedServer) start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.models = append(f.models, body.Model)
		fail, dims := f.fail, f.dims
		f.mu.Unlock()
		if r.URL.Path != "/embeddings" || fail {
			http.Error(w, "model not found", http.StatusInternalServerError)
			return
		}
		vec := make([]float64, dims)
		vec[0] = 1
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": vec}}})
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
