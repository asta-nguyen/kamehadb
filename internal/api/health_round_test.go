package api

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore"
	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

// slowProbeAdapter records how many probes run at once and how many adapters
// were built.
type slowProbeAdapter struct {
	engines.UnsupportedAdapter
	running, peak *atomic.Int32
}

func (a *slowProbeAdapter) TestConnection(context.Context) (*engines.TestConnectionResult, error) {
	n := a.running.Add(1)
	for {
		p := a.peak.Load()
		if n <= p || a.peak.CompareAndSwap(p, n) {
			break
		}
	}
	time.Sleep(20 * time.Millisecond)
	a.running.Add(-1)
	return &engines.TestConnectionResult{Success: true}, nil
}

func (a *slowProbeAdapter) Close() error { return nil }

// A health round probes every saved profile with a fresh connection, at most
// healthCheckConcurrency at a time, and leaves no pool behind for profiles
// the user never opened. A profile with an open pool reuses it. (Why)
func TestHealthRoundIsBoundedAndOpensNoPools(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	db := testDBEmpty(t, st)
	var running, peak, built atomic.Int32
	if err := db.Registry.Register(engines.KindSQLite, func(context.Context, dbcore.Config) (dbcore.Provider, error) {
		built.Add(1)
		return dbcore.NewSQLProvider(&slowProbeAdapter{running: &running, peak: &peak}), nil
	}); err != nil {
		t.Fatal(err)
	}
	const profiles = 3 * healthCheckConcurrency
	ids := make([]string, 0, profiles)
	for i := range profiles {
		name, kind, path := fmt.Sprintf("p%d", i), engines.KindSQLite, filepath.Join(t.TempDir(), "x.db")
		p, err := st.CreateProfile(store.ProfileInput{Name: &name, Kind: &kind, FilePath: &path})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	svc := NewConnectionsService(st, db)
	results, err := svc.CheckAllHealth()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if !results[id].Success {
			t.Fatalf("profile %s: %+v", id, results[id])
		}
		if db.Has(id) {
			t.Fatalf("health round left a pool open for %s", id)
		}
	}
	if got := peak.Load(); got > healthCheckConcurrency {
		t.Fatalf("peak concurrent probes = %d, want <= %d", got, healthCheckConcurrency)
	}

	// Once the user opens a connection, health reuses that pool.
	if _, err := db.Get(context.Background(), ids[0]); err != nil {
		t.Fatal(err)
	}
	before := built.Load()
	if res, err := svc.testConnectionByKind(ids[0], engines.ConnProfile{Kind: engines.KindSQLite}); err != nil || !res.Success {
		t.Fatalf("probe of open connection: %v %+v", err, res)
	}
	if built.Load() != before {
		t.Fatal("probe of an open connection built a new provider")
	}
}

// hangingProbeAdapter outlives the caller's timeout: it sleeps, or blocks
// until block is closed when block is set.
type hangingProbeAdapter struct {
	engines.UnsupportedAdapter
	running, peak, started *atomic.Int32
	block                  chan struct{}
}

func (a *hangingProbeAdapter) TestConnection(context.Context) (*engines.TestConnectionResult, error) {
	a.started.Add(1)
	n := a.running.Add(1)
	for {
		p := a.peak.Load()
		if n <= p || a.peak.CompareAndSwap(p, n) {
			break
		}
	}
	if a.block != nil {
		<-a.block
	} else {
		time.Sleep(150 * time.Millisecond)
	}
	a.running.Add(-1)
	return &engines.TestConnectionResult{Success: true}, nil
}

func (a *hangingProbeAdapter) Close() error { return nil }

func healthRoundService(t *testing.T, a *hangingProbeAdapter, profiles int) *ConnectionsService {
	t.Helper()
	old := connTestTimeout
	connTestTimeout = 10 * time.Millisecond
	t.Cleanup(func() { connTestTimeout = old })

	st, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	db := testDBEmpty(t, st)
	if err := db.Registry.Register(engines.KindSQLite, func(context.Context, dbcore.Config) (dbcore.Provider, error) {
		return dbcore.NewSQLProvider(a), nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := range profiles {
		name, kind, path := fmt.Sprintf("p%d", i), engines.KindSQLite, filepath.Join(t.TempDir(), "x.db")
		if _, err := st.CreateProfile(store.ProfileInput{Name: &name, Kind: &kind, FilePath: &path}); err != nil {
			t.Fatal(err)
		}
	}
	return NewConnectionsService(st, db)
}

// A probe that outlives its caller's timeout keeps its slot, so the limit
// bounds live probes, not only waiting callers. (Why)
func TestHealthRoundHoldsSlotUntilProbeReturns(t *testing.T) {
	var running, peak, started atomic.Int32
	profiles := healthCheckConcurrency + 4
	svc := healthRoundService(t, &hangingProbeAdapter{running: &running, peak: &peak, started: &started}, profiles)
	if _, err := svc.CheckAllHealth(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for (started.Load() < int32(profiles) || running.Load() > 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := started.Load(); got != int32(profiles) {
		t.Fatalf("%d of %d probes ran", got, profiles)
	}
	if got := peak.Load(); got > healthCheckConcurrency {
		t.Fatalf("peak live probes = %d, want <= %d", got, healthCheckConcurrency)
	}
}

// Probes that never return use up every slot, yet the round still ends with
// timeouts, and the next round joins them instead of starting more. (Why)
func TestHealthRoundEndsWhenProbesNeverReturn(t *testing.T) {
	var running, peak, started atomic.Int32
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	profiles := healthCheckConcurrency + 4
	svc := healthRoundService(t, &hangingProbeAdapter{running: &running, peak: &peak, started: &started, block: block}, profiles)
	for round := range 2 {
		done := make(chan map[string]HealthResult, 1)
		go func() {
			res, _ := svc.CheckAllHealth()
			done <- res
		}()
		select {
		case res := <-done:
			if len(res) != profiles {
				t.Fatalf("round %d: %d results, want %d", round, len(res), profiles)
			}
			for id, r := range res {
				if r.Success {
					t.Fatalf("round %d: %s reported healthy while its probe hangs", round, id)
				}
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("round %d never ended", round)
		}
	}
	if got := started.Load(); got != healthCheckConcurrency {
		t.Fatalf("probes started = %d, want %d", got, healthCheckConcurrency)
	}
}
