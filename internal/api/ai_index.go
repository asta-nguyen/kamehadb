package api

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/ai"
	appengines "github.com/asta-nguyen/kamehadb/internal/engines"
	"github.com/asta-nguyen/kamehadb/internal/logs"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

const (
	// schemaIndexRefresh is how long a connection's schema index is trusted
	// before the next chat re-reads the schema. A refresh re-embeds only the
	// tables whose definition hash changed, so after the first build it costs
	// a few catalog queries per schema.
	schemaIndexRefresh = 10 * time.Minute
	// schemaIndexTimeout bounds one background build, embeddings included.
	schemaIndexTimeout = 5 * time.Minute
	// schemaIndexShutdownWait bounds how long app shutdown waits for a
	// cancelled build to return before the store and pools are closed.
	schemaIndexShutdownWait = 5 * time.Second
)

// schemaIndexBuilder is ai.BuildSchemaIndex; tests replace it.
type schemaIndexBuilder func(ctx context.Context, s *store.Store, adapter engines.SQLAdapter, connectionID, provider string, config ai.ProviderConfig, force bool) (int, error)

// schemaIndexer builds each SQL connection's AI schema index in the
// background, starting from the first chat on that connection rather than at
// app startup, so launching the app opens no database connections. (Why)
//
// The index is refreshed when a chat arrives and any of these hold: it was
// never built in this run of the app, the last build is older than
// schemaIndexRefresh, the chat uses another provider than the last build
// (another embedding space), or the schema was marked stale by the schema
// refresh action or a connection change. Chats never wait for a build; until
// the first build finishes they use the full schema as before.
//
// Search results come from the stored index, so a chat searches it only when
// ready reports that the last build started after the last invalidation and
// finished successfully in this run of the app, for the same provider. While a
// rebuild after a schema refresh or connection change runs, and after a failed
// build, chats use the full schema rather than an index that may describe the
// old schema. (Why)
type schemaIndexer struct {
	st     *store.Store
	lookup appengines.SQLLookup
	build  schemaIndexBuilder
	now    func() time.Time

	// root is cancelled by close, so builds stop when the app shuts down
	// instead of writing to a closed store for up to schemaIndexTimeout.
	root       context.Context
	cancelRoot context.CancelFunc

	mu     sync.Mutex
	state  map[string]*schemaIndexState
	closed bool
	wg     sync.WaitGroup
}

type schemaIndexState struct {
	running  bool
	stale    bool
	rebuild  bool // the next build embeds every table again
	provider string
	finished time.Time

	// gen counts invalidations. builtGen and builtProvider describe the last
	// successful build in this run; built is false until one finishes.
	gen           int
	built         bool
	builtGen      int
	builtProvider string
}

func newSchemaIndexer(st *store.Store, lookup appengines.SQLLookup) *schemaIndexer {
	root, cancel := context.WithCancel(context.Background())
	return &schemaIndexer{
		st:         st,
		lookup:     lookup,
		build:      ai.BuildSchemaIndex,
		now:        time.Now,
		root:       root,
		cancelRoot: cancel,
		state:      map[string]*schemaIndexState{},
	}
}

// ensure starts a background build for connectionID when its index is
// missing or due for a refresh, and reports whether it started one.
func (x *schemaIndexer) ensure(connectionID, provider string, config ai.ProviderConfig) bool {
	x.mu.Lock()
	if x.closed {
		x.mu.Unlock()
		return false
	}
	st := x.state[connectionID]
	if st == nil {
		st = &schemaIndexState{}
		x.state[connectionID] = st
	}
	fresh := !st.finished.IsZero() && !st.stale && st.provider == provider &&
		x.now().Sub(st.finished) < schemaIndexRefresh
	if st.running || fresh {
		x.mu.Unlock()
		return false
	}
	st.running, st.stale, st.provider = true, false, provider
	gen, force := st.gen, st.rebuild
	st.rebuild = false
	x.wg.Add(1)
	x.mu.Unlock()

	go x.run(connectionID, provider, config, gen, force)
	return true
}

// ready reports whether connectionID's stored index can be searched for a
// chat using provider; see schemaIndexer.
func (x *schemaIndexer) ready(connectionID, provider string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	st := x.state[connectionID]
	return st != nil && st.built && st.builtGen == st.gen && st.builtProvider == provider
}

func (x *schemaIndexer) run(connectionID, provider string, config ai.ProviderConfig, gen int, force bool) {
	defer x.wg.Done()
	ctx, cancel := context.WithTimeout(x.root, schemaIndexTimeout)
	defer cancel()
	start := x.now()
	count, err := x.buildOnce(ctx, connectionID, provider, config, force)
	switch {
	case err != nil:
		logs.Warn("ai-indexer", fmt.Sprintf("%s: schema index not updated: %v", connectionID, err))
	case count > 0:
		logs.Info("ai-indexer", fmt.Sprintf("%s: indexed %d tables in %s", connectionID, count, x.now().Sub(start).Round(time.Millisecond)))
	default:
		logs.Debug("ai-indexer", fmt.Sprintf("%s: schema index unchanged", connectionID))
	}

	x.mu.Lock()
	defer x.mu.Unlock()
	if st := x.state[connectionID]; st != nil {
		// A failed build also waits for schemaIndexRefresh, so an unreachable
		// database is not retried on every chat; chats keep the full-schema
		// fallback meanwhile.
		st.running = false
		st.finished = x.now()
		if err != nil {
			// The stored index may now be part-written or describe an old
			// schema, so chats use the full schema until a build succeeds.
			st.built = false
			st.rebuild = st.rebuild || force
		} else {
			st.built, st.builtGen, st.builtProvider = true, gen, provider
		}
	}
}

func (x *schemaIndexer) buildOnce(ctx context.Context, connectionID, provider string, config ai.ProviderConfig, force bool) (count int, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	adapter, err := x.lookup.Get(ctx, connectionID)
	if err != nil {
		return 0, err
	}
	return x.build(ctx, x.st, adapter, connectionID, provider, config, force)
}

// invalidate marks a connection's index stale so the next chat rebuilds it.
// A build that is running keeps going; the mark survives it.
func (x *schemaIndexer) invalidate(connectionID string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if st := x.state[connectionID]; st != nil {
		st.stale = true
		st.gen++
	}
}

// rebuild marks a connection's index stale and has the next build embed
// every table again, for vectors of the wrong size (see ai.ErrIndexDimension).
func (x *schemaIndexer) rebuild(connectionID string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if st := x.state[connectionID]; st != nil {
		st.stale, st.rebuild = true, true
		st.gen++
	}
}

// wait blocks until running builds finish (tests).
func (x *schemaIndexer) wait() { x.wg.Wait() }

// close cancels running builds, refuses new ones and waits up to timeout for
// the running ones to return. It reports whether they all returned in time.
// What: called once at app shutdown, before the store and pools close.
// Why: a build left running would keep querying a closed pool and writing
// to a closed store. How: cancelling root cancels every build's context, and
// the bounded wait keeps a build that ignores its context from blocking quit.
func (x *schemaIndexer) close(timeout time.Duration) bool {
	x.mu.Lock()
	x.closed = true
	x.mu.Unlock()
	x.cancelRoot()

	done := make(chan struct{})
	go func() {
		x.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
