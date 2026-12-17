package api

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/ai"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

type indexLookup struct{ err error }

func (l indexLookup) Get(context.Context, string) (engines.SQLAdapter, error) {
	if l.err != nil {
		return nil, l.err
	}
	return &engines.UnsupportedAdapter{Kind: "postgres"}, nil
}

type recordedBuilds struct {
	mu      sync.Mutex
	calls   []string
	release chan struct{}
}

func (r *recordedBuilds) build(_ context.Context, _ *store.Store, _ engines.SQLAdapter, connectionID, provider string, _ ai.ProviderConfig, _ bool) (int, error) {
	if r.release != nil {
		<-r.release
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, connectionID+"/"+provider)
	return 1, nil
}

func (r *recordedBuilds) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func newTestIndexer(lookup indexLookup, b *recordedBuilds, now *time.Time) *schemaIndexer {
	x := newSchemaIndexer(nil, lookup)
	x.build = b.build
	x.now = func() time.Time { return *now }
	return x
}

// The first chat starts one background build; later chats reuse the index
// until it is stale, too old, or built for another provider.
func TestSchemaIndexerRefreshPolicy(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	b := &recordedBuilds{}
	x := newTestIndexer(indexLookup{}, b, &now)
	cfg := ai.ProviderConfig{}

	if !x.ensure("c1", "openai", cfg) {
		t.Fatal("first chat did not start a build")
	}
	x.wait()
	if x.ensure("c1", "openai", cfg) {
		t.Fatal("fresh index rebuilt")
	}

	now = now.Add(schemaIndexRefresh)
	if !x.ensure("c1", "openai", cfg) {
		t.Fatal("expired index not rebuilt")
	}
	x.wait()

	if !x.ensure("c1", "gemini", cfg) {
		t.Fatal("provider change did not rebuild")
	}
	x.wait()

	x.invalidate("c1")
	if !x.ensure("c1", "gemini", cfg) {
		t.Fatal("stale index not rebuilt")
	}
	x.wait()

	if !x.ensure("c2", "gemini", cfg) {
		t.Fatal("another connection shares the first one's state")
	}
	x.wait()
	if got := b.count(); got != 5 {
		t.Fatalf("builds = %d, want 5: %v", got, b.calls)
	}
}

// Chats during a build do not start a second one, and a schema refresh during
// the build is kept for the next chat.
func TestSchemaIndexerSingleFlight(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	b := &recordedBuilds{release: make(chan struct{})}
	x := newTestIndexer(indexLookup{}, b, &now)

	if !x.ensure("c1", "openai", ai.ProviderConfig{}) {
		t.Fatal("no build started")
	}
	for i := 0; i < 3; i++ {
		if x.ensure("c1", "openai", ai.ProviderConfig{}) {
			t.Fatal("second build started while one runs")
		}
	}
	x.invalidate("c1")
	close(b.release)
	x.wait()
	if !x.ensure("c1", "openai", ai.ProviderConfig{}) {
		t.Fatal("invalidation during a build was lost")
	}
	x.wait()
	if got := b.count(); got != 2 {
		t.Fatalf("builds = %d, want 2", got)
	}
}

// An unreachable database is not retried on every chat.
func TestSchemaIndexerFailureWaits(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	b := &recordedBuilds{}
	x := newTestIndexer(indexLookup{err: errors.New("connection refused")}, b, &now)

	x.ensure("c1", "openai", ai.ProviderConfig{})
	x.wait()
	if x.ensure("c1", "openai", ai.ProviderConfig{}) {
		t.Fatal("failed build retried immediately")
	}
	now = now.Add(schemaIndexRefresh)
	if !x.ensure("c1", "openai", ai.ProviderConfig{}) {
		t.Fatal("failed build never retried")
	}
	x.wait()
	if b.count() != 0 {
		t.Fatal("builder called without an adapter")
	}
}
