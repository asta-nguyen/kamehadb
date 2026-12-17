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
type schemaIndexer struct {
	st     *store.Store
	lookup appengines.SQLLookup
	build  schemaIndexBuilder
	now    func() time.Time

	mu    sync.Mutex
	state map[string]*schemaIndexState
	wg    sync.WaitGroup
}

type schemaIndexState struct {
	running  bool
	stale    bool
	provider string
	finished time.Time
}

func newSchemaIndexer(st *store.Store, lookup appengines.SQLLookup) *schemaIndexer {
	return &schemaIndexer{
		st:     st,
		lookup: lookup,
		build:  ai.BuildSchemaIndex,
		now:    time.Now,
		state:  map[string]*schemaIndexState{},
	}
}

// ensure starts a background build for connectionID when its index is
// missing or due for a refresh, and reports whether it started one.
func (x *schemaIndexer) ensure(connectionID, provider string, config ai.ProviderConfig) bool {
	x.mu.Lock()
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
	x.wg.Add(1)
	x.mu.Unlock()

	go x.run(connectionID, provider, config)
	return true
}

func (x *schemaIndexer) run(connectionID, provider string, config ai.ProviderConfig) {
	defer x.wg.Done()
	ctx, cancel := context.WithTimeout(context.Background(), schemaIndexTimeout)
	defer cancel()
	start := x.now()
	count, err := x.buildOnce(ctx, connectionID, provider, config)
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
	}
}

func (x *schemaIndexer) buildOnce(ctx context.Context, connectionID, provider string, config ai.ProviderConfig) (count int, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	adapter, err := x.lookup.Get(ctx, connectionID)
	if err != nil {
		return 0, err
	}
	return x.build(ctx, x.st, adapter, connectionID, provider, config, false)
}

// invalidate marks a connection's index stale so the next chat rebuilds it.
// A build that is running keeps going; the mark survives it.
func (x *schemaIndexer) invalidate(connectionID string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if st := x.state[connectionID]; st != nil {
		st.stale = true
	}
}

// wait blocks until running builds finish (tests).
func (x *schemaIndexer) wait() { x.wg.Wait() }
