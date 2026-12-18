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
	forced  []bool
	release chan struct{}
	err     error
}

func (r *recordedBuilds) build(_ context.Context, _ *store.Store, _ engines.SQLAdapter, connectionID, provider string, _ ai.ProviderConfig, force bool) (int, error) {
	if r.release != nil {
		<-r.release
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, connectionID+"/"+provider)
	r.forced = append(r.forced, force)
	if r.err != nil {
		return 0, r.err
	}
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

// Chats search the stored index only after a build in this run caught up
// with the last schema refresh, for the same provider.
func TestSchemaIndexerReady(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	b := &recordedBuilds{release: make(chan struct{}, 4)}
	x := newTestIndexer(indexLookup{}, b, &now)

	if x.ready("c1", "openai") {
		t.Fatal("ready before any build in this run")
	}
	x.ensure("c1", "openai", ai.ProviderConfig{})
	if x.ready("c1", "openai") {
		t.Fatal("ready while the first build runs")
	}
	b.release <- struct{}{}
	x.wait()
	if !x.ready("c1", "openai") {
		t.Fatal("not ready after a successful build")
	}
	if x.ready("c1", "gemini") {
		t.Fatal("ready for another provider's embedding space")
	}

	// A schema refresh makes the stored index untrusted until a build that
	// started after it finishes, including during that build.
	x.invalidate("c1")
	if x.ready("c1", "openai") {
		t.Fatal("ready after the schema was refreshed")
	}
	x.ensure("c1", "openai", ai.ProviderConfig{})
	x.invalidate("c1") // refreshed again while the rebuild runs
	b.release <- struct{}{}
	x.wait()
	if x.ready("c1", "openai") {
		t.Fatal("ready from a build that started before the last refresh")
	}
	x.ensure("c1", "openai", ai.ProviderConfig{})
	b.release <- struct{}{}
	x.wait()
	if !x.ready("c1", "openai") {
		t.Fatal("not ready after catching up")
	}

	// A rebuild that fails after a good build may have left a part-written
	// index, so chats stop searching it.
	b.mu.Lock()
	b.err = errors.New("embedding endpoint down")
	b.mu.Unlock()
	now = now.Add(schemaIndexRefresh)
	if !x.ensure("c1", "openai", ai.ProviderConfig{}) {
		t.Fatal("old index not rebuilt")
	}
	b.release <- struct{}{}
	x.wait()
	if x.ready("c1", "openai") {
		t.Fatal("ready after a failed rebuild")
	}

	// A failed build leaves the index untrusted.
	f := newTestIndexer(indexLookup{err: errors.New("connection refused")}, &recordedBuilds{}, &now)
	f.ensure("c1", "openai", ai.ProviderConfig{})
	f.wait()
	if f.ready("c1", "openai") {
		t.Fatal("ready after a failed build")
	}
}

// close cancels a running build, waits for it and refuses new builds, so
// shutdown does not leave a build writing to a closed store.
func TestSchemaIndexerCloseCancelsBuild(t *testing.T) {
	x := newSchemaIndexer(nil, indexLookup{})
	started := make(chan struct{})
	var cancelled bool
	x.build = func(ctx context.Context, _ *store.Store, _ engines.SQLAdapter, _, _ string, _ ai.ProviderConfig, _ bool) (int, error) {
		close(started)
		<-ctx.Done()
		cancelled = true
		return 0, ctx.Err()
	}
	if !x.ensure("c1", "openai", ai.ProviderConfig{}) {
		t.Fatal("first chat did not start a build")
	}
	<-started
	if !x.close(5 * time.Second) {
		t.Fatal("close timed out with a build that honours its context")
	}
	if !cancelled {
		t.Fatal("build was not cancelled")
	}
	if x.ensure("c2", "openai", ai.ProviderConfig{}) {
		t.Fatal("a build started after close")
	}
}

// close does not block shutdown on a build that ignores its context.
func TestSchemaIndexerCloseIsBounded(t *testing.T) {
	x := newSchemaIndexer(nil, indexLookup{})
	release := make(chan struct{})
	defer close(release)
	x.build = func(context.Context, *store.Store, engines.SQLAdapter, string, string, ai.ProviderConfig, bool) (int, error) {
		<-release
		return 0, nil
	}
	x.ensure("c1", "openai", ai.ProviderConfig{})
	if x.close(20 * time.Millisecond) {
		t.Fatal("close reported success while the build still ran")
	}
}

// Vectors of the wrong size make the next build embed every table again,
// once; the build after that is incremental.
func TestSchemaIndexerRebuildForcesFullBuildOnce(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	b := &recordedBuilds{}
	x := newTestIndexer(indexLookup{}, b, &now)
	cfg := ai.ProviderConfig{}
	x.ensure("c1", "openai", cfg)
	x.wait()
	x.rebuild("c1")
	if x.ready("c1", "openai") {
		t.Fatal("index still searched after a size mismatch")
	}
	if !x.ensure("c1", "openai", cfg) {
		t.Fatal("rebuild did not start a build")
	}
	x.wait()
	x.invalidate("c1")
	x.ensure("c1", "openai", cfg)
	x.wait()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.forced) != 3 || b.forced[0] || !b.forced[1] || b.forced[2] {
		t.Fatalf("forced builds: %v, want [false true false]", b.forced)
	}
}
