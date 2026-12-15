package gateway

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
	"k8s.io/apimachinery/pkg/types"
)

func healthyStats(capacity, queue int) mockinference.Stats {
	return mockinference.Stats{Ready: true, Simulation: true, Capacity: capacity, QueueCapacity: queue, MaxWorkUnits: 256, BaseDelayMS: 10, WorkUnitDelayMS: 1}
}

func routingEndpoints(count int) []Endpoint {
	endpoints := make([]Endpoint, count)
	for i := range endpoints {
		endpoints[i] = Endpoint{Namespace: "models", PodName: fmt.Sprintf("pod-%03d", i), PodUID: types.UID(fmt.Sprintf("uid-%03d", i)), Address: fmt.Sprintf("10.0.%d.%d", i/250, i%250+1), Port: 8080}
	}
	return endpoints
}

func testRouter(t *testing.T, source EndpointSource, policies ...string) *Router {
	t.Helper()
	cfg := DefaultRoutingConfig()
	if len(policies) > 0 {
		cfg.Policy = policies[0]
	}
	r, err := NewRouter(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	r.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) { return healthyStats(256, 0), nil }
	return r
}

func refreshRouter(t *testing.T, r *Router) {
	t.Helper()
	if err := r.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRoundRobinStableOrderAndMembership(t *testing.T) {
	all := routingEndpoints(4)
	current := slices.Clone(all[:3])
	r := testRouter(t, sourceFunc(func() []Endpoint { return slices.Clone(current) }))
	refreshRouter(t, r)
	selectWant := func(want Endpoint) {
		t.Helper()
		got, done, err := r.Select(1)
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		if got != want {
			t.Fatalf("got %s want %s", got.ID(), want.ID())
		}
	}
	for i := 0; i < 6; i++ {
		selectWant(all[i%3])
		slices.Reverse(current)
	} // Source/list order is irrelevant.
	// Last was pod-002. Removing it resumes from the next greater identity,
	// wrapping to pod-000; adding pod-003 later does not reset the cursor.
	current = slices.Clone(all[:2])
	refreshRouter(t, r)
	selectWant(all[0])
	current = slices.Clone(all)
	refreshRouter(t, r)
	selectWant(all[1])
	selectWant(all[2])
	selectWant(all[3])
	current = nil
	refreshRouter(t, r)
	if _, _, err := r.Select(1); !errors.Is(err, ErrNoEligibleBackend) || r.Ready() {
		t.Fatal("empty pool routed")
	}
}

func TestRoundRobinEligibilityWithoutLoadRanking(t *testing.T) {
	endpoints := routingEndpoints(4)
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }))
	stats := map[string]mockinference.Stats{}
	for _, e := range endpoints {
		stats[e.ID()] = healthyStats(4, 16)
	}
	busy := stats[endpoints[0].ID()]
	busy.ActiveRequests = 3
	busy.ActiveWorkUnits = 30
	busy.QueuedRequests = 8
	busy.QueuedWorkUnits = 80
	busy.SimulatedGPUBusyPercent = 75
	stats[endpoints[0].ID()] = busy
	small := stats[endpoints[2].ID()]
	small.MaxWorkUnits = 1
	stats[endpoints[2].ID()] = small
	unready := stats[endpoints[3].ID()]
	unready.Ready = false
	stats[endpoints[3].ID()] = unready
	r.fetchStats = func(_ context.Context, e Endpoint) (mockinference.Stats, error) { return stats[e.ID()], nil }
	refreshRouter(t, r)
	for i := 0; i < 6; i++ {
		e, done, err := r.Select(2)
		if err != nil {
			t.Fatal(err)
		}
		done()
		if e != endpoints[i%2] {
			t.Fatalf("RR ranked load or selected ineligible pod: %s", e.ID())
		}
	}
	full := healthyStats(1, 0)
	full.ActiveRequests = 1
	full.ActiveWorkUnits = 1
	full.SimulatedGPUBusyPercent = 100
	for _, e := range endpoints {
		stats[e.ID()] = full
	}
	refreshRouter(t, r)
	if _, _, err := r.Select(1); !errors.Is(err, ErrNoEligibleBackend) {
		t.Fatal("full backends accepted work")
	}
	if !r.Ready() {
		t.Fatal("transient saturation changed observation readiness")
	}
}

func TestStatsFreshnessReadinessAndFailureRecovery(t *testing.T) {
	endpoints := routingEndpoints(1)
	now := time.Now()
	fail := false
	stats := healthyStats(2, 16)
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }))
	r.now = func() time.Time { return now }
	r.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) {
		if fail {
			return mockinference.Stats{}, errors.New("backend down")
		}
		return stats, nil
	}
	if r.Ready() {
		t.Fatal("ready without stats")
	}
	if _, _, err := r.Select(1); err == nil {
		t.Fatal("missing stats admitted work")
	}
	refreshRouter(t, r)
	if !r.Ready() {
		t.Fatal("fresh stats not ready")
	}
	fail = true
	now = now.Add(900 * time.Millisecond)
	if err := r.Refresh(context.Background()); err == nil || !r.Ready() {
		t.Fatal("failed poll should retain only still-fresh observations")
	}
	now = now.Add(100 * time.Millisecond)
	if r.Ready() {
		t.Fatal("failed poll extended stats freshness")
	}
	if _, _, err := r.Select(1); err == nil {
		t.Fatal("expired stats admitted work")
	}
	fail = false
	refreshRouter(t, r)
	if !r.Ready() {
		t.Fatal("stats did not recover")
	}
	stats.Ready = false
	refreshRouter(t, r)
	if r.Ready() {
		t.Fatal("explicit unready stats were ignored")
	}
	stats.Ready = true
	refreshRouter(t, r)
	// An invalid sample is a failed refresh, never an extension of the TTL.
	stats.ActiveRequests = -1
	now = now.Add(time.Second)
	if err := r.Refresh(context.Background()); err == nil || r.Ready() {
		t.Fatal("invalid stats renewed eligibility")
	}
}

func TestReservationRetirementAcrossPolls(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		t.Run(policy, func(t *testing.T) {
			endpoints := routingEndpoints(1)
			r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), policy)
			r.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) { return healthyStats(1, 1), nil }
			refreshRouter(t, r)
			_, doneA, err := r.Select(3)
			if err != nil {
				t.Fatal(err)
			}
			token, ok := r.beginSample(endpoints[0])
			if !ok {
				t.Fatal("sample did not begin")
			}
			doneA()
			doneA() // Completion is idempotent.
			_, doneB, err := r.Select(5)
			if err != nil {
				t.Fatal(err)
			}
			r.publish(endpoints[0], token, healthyStats(1, 1))
			if _, _, err := r.Select(1); err == nil {
				t.Fatal("poll retired work completed/dispatched after poll start")
			}
			state := r.states[endpoints[0].ID()]
			if state.pending != 2 || state.pendingWork != 8 || state.inFlight != 1 || state.completed != 1 {
				t.Fatalf("reservation accounting: %+v", state)
			}
			refreshRouter(t, r) // A completed before this poll: retire A, retain B.
			if state.pending != 1 || state.pendingWork != 5 || state.completed != 0 {
				t.Fatalf("retirement lost active work: %+v", state)
			}
			doneB()
			refreshRouter(t, r)
			if state.pending != 0 || state.pendingWork != 0 || state.inFlight != 0 || state.completed != 0 {
				t.Fatalf("reservation leak: %+v", state)
			}

		})
	}
}

func TestConcurrentRoundRobinAndBoundedAdmission(t *testing.T) {
	endpoints := routingEndpoints(3)
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }))
	refreshRouter(t, r)
	counts := sync.Map{}
	var wg sync.WaitGroup
	for i := 0; i < 240; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, done, err := r.Select(1)
			if err != nil {
				t.Error(err)
				return
			}
			value, _ := counts.LoadOrStore(e.ID(), &atomic.Int32{})
			value.(*atomic.Int32).Add(1)
			done()
		}()
	}
	wg.Wait()
	for _, e := range endpoints {
		value, ok := counts.Load(e.ID())
		if !ok || value.(*atomic.Int32).Load() != 80 {
			t.Fatalf("concurrent RR imbalance: %s %v", e.ID(), value)
		}
	}
	// Multiple simultaneous callers cannot reserve the same last free slot.
	r.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) { return healthyStats(1, 0), nil }
	refreshRouter(t, r)
	var accepted atomic.Int32
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, done, err := r.Select(1)
			if err == nil {
				accepted.Add(1)
				done()
			} else if !errors.Is(err, ErrNoEligibleBackend) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 3 {
		t.Fatalf("stale stats oversubscribed admission: %d", accepted.Load())
	}
	refreshRouter(t, r)
	for _, state := range r.states {
		if state.pending != 0 {
			t.Fatal("completed reservations did not retire")
		}
	}
}

func TestMembershipChangeDuringPollAndReplacement(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		t.Run(policy, func(t *testing.T) {
			endpoints := routingEndpoints(1)
			current := slices.Clone(endpoints)
			r := testRouter(t, sourceFunc(func() []Endpoint { return slices.Clone(current) }), policy)
			refreshRouter(t, r)
			_, complete, err := r.Select(2)
			if err != nil {
				t.Fatal(err)
			}
			token, _ := r.beginSample(endpoints[0])
			current = nil
			if r.Ready() {
				t.Fatal("removed endpoint ready")
			}
			if len(r.states) != 1 {
				t.Fatal("in-flight retired state discarded")
			}
			current = slices.Clone(endpoints)
			if r.Ready() {
				t.Fatal("rejoined endpoint reused old stats")
			}
			r.publish(endpoints[0], token, healthyStats(256, 0))
			if r.Ready() {
				t.Fatal("old poll resurrected a removed/rejoined member")
			}
			refreshRouter(t, r)
			oldState := r.states[endpoints[0].ID()]
			if oldState.pending != 1 {
				t.Fatal("temporary removal lost in-flight reservation")
			}
			current[0].PodUID = "replacement-uid"
			refreshRouter(t, r)
			newState := r.states[current[0].ID()]
			if newState == oldState || newState.pending != 0 {
				t.Fatal("replacement inherited routing state")
			}
			complete()
			if len(r.states) != 1 {
				t.Fatal("retired state leaked after completion")
			}

		})
	}
}

func TestStatsWorkerBoundAndPollCancellation(t *testing.T) {
	endpoints := routingEndpoints(24)
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }))
	var active, maximum, calls atomic.Int32
	r.fetchStats = func(ctx context.Context, _ Endpoint) (mockinference.Stats, error) {
		n := active.Add(1)
		defer active.Add(-1)
		calls.Add(1)
		for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
		}
		<-ctx.Done()
		return mockinference.Stats{}, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Refresh(ctx) }()
	deadline := time.Now().Add(time.Second)
	for calls.Load() < 8 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("poll cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("poll workers leaked")
	}
	if maximum.Load() != 8 || active.Load() != 0 || r.Ready() {
		t.Fatalf("unbounded/leaked workers: max=%d active=%d", maximum.Load(), active.Load())
	}
}

func TestRoutingPollLifecycle(t *testing.T) {
	endpoints := routingEndpoints(1)
	cfg := DefaultRoutingConfig()
	cfg.RefreshInterval = 5 * time.Millisecond
	cfg.StatsTimeout = 20 * time.Millisecond
	cfg.MaxAge = 100 * time.Millisecond
	r, err := NewRouter(sourceFunc(func() []Endpoint { return endpoints }), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var calls, active, maximum atomic.Int32
	r.fetchStats = func(ctx context.Context, _ Endpoint) (mockinference.Stats, error) {
		n := active.Add(1)
		defer active.Add(-1)
		calls.Add(1)
		for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
		}
		select {
		case <-time.After(12 * time.Millisecond):
			return healthyStats(2, 16), nil
		case <-ctx.Done():
			return mockinference.Stats{}, ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	deadline := time.Now().Add(time.Second)
	for calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("routing poller did not stop")
	}
	if maximum.Load() != 1 || active.Load() != 0 || r.Ready() {
		t.Fatal("overlapping waves or ready after shutdown")
	}
	if _, _, err := r.Select(1); err == nil {
		t.Fatal("closed router selected backend")
	}
}

func TestRoutingConfiguration(t *testing.T) {
	source := sourceFunc(func() []Endpoint { return nil })
	for _, policy := range []string{"random", "discovery_first", "ROUND_ROBIN", "LEAST_QUEUE", "WEIGHTED"} {
		cfg := DefaultRoutingConfig()
		cfg.Policy = policy
		if _, err := NewRouter(source, cfg); err == nil {
			t.Fatalf("accepted unimplemented policy %s", policy)
		}
		if _, err := NewServer(source, ServerConfig{RequestTimeout: time.Second, MaxInFlight: 1, Policy: policy}); err == nil {
			t.Fatalf("server accepted %s", policy)
		}
		if err := (Config{Port: 8080, Namespace: "models", BackendService: "mock", Policy: policy}).Validate(); err == nil {
			t.Fatalf("startup accepted %s", policy)
		}
	}
	for _, edit := range []func(*RoutingConfig){func(c *RoutingConfig) { c.Workers = 9 }, func(c *RoutingConfig) { c.Workers = 0 }, func(c *RoutingConfig) { c.MaxAge = c.RefreshInterval }, func(c *RoutingConfig) { c.StatsTimeout = c.MaxAge }, func(c *RoutingConfig) { c.StatsTimeout = 0 }} {
		cfg := DefaultRoutingConfig()
		edit(&cfg)
		if _, err := NewRouter(source, cfg); err == nil {
			t.Fatalf("accepted invalid routing config: %+v", cfg)
		}
	}
	if _, err := NewRouter(nil, DefaultRoutingConfig()); err == nil {
		t.Fatal("nil source accepted")
	}
	r := testRouter(t, source)
	if !reflect.DeepEqual(r.cfg, DefaultRoutingConfig()) {
		t.Fatal("routing defaults drifted")
	}
}

func TestConcurrentMembershipRefreshAndSelection(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		t.Run(policy, func(t *testing.T) {
			pool := routingEndpoints(3)
			var live atomic.Pointer[[]Endpoint]
			initial := slices.Clone(pool)
			live.Store(&initial)
			r := testRouter(t, sourceFunc(func() []Endpoint { return slices.Clone(*live.Load()) }), policy)
			refreshRouter(t, r)
			var wg sync.WaitGroup
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for j := 0; j < 120; j++ {
						_, done, err := r.Select(1)
						if err == nil {
							done()
						} else if !errors.Is(err, ErrNoEligibleBackend) {
							t.Error(err)
						}
					}
				}()
			}
			for i := 0; i < 40; i++ {
				next := slices.Clone(pool[:2+i%2])
				if i%3 == 0 {
					next[0].PodUID = types.UID(fmt.Sprintf("replacement-%d", i))
				}
				live.Store(&next)
				refreshRouter(t, r)
				r.mu.Lock()
				for _, state := range r.states {
					if state.pending < 0 || state.pendingWork < 0 || state.inFlight < 0 || state.completed < 0 || state.pending != state.inFlight+state.completed {
						t.Errorf("inconsistent concurrent reservations: %+v", state)
					}
				}
				r.mu.Unlock()
			}
			wg.Wait()
			refreshRouter(t, r)
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(r.states) != len(*live.Load()) {
				t.Fatal("retired membership states leaked")
			}
			for _, state := range r.states {
				if state.pending != 0 || state.pendingWork != 0 || state.inFlight != 0 {
					t.Fatalf("concurrent reservation leak: %+v", state)
				}
			}

		})
	}
}
