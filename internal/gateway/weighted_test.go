package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

func TestBackendWeightFormula(t *testing.T) {
	for _, tc := range []struct {
		name           string
		stats          mockinference.Stats
		pending, units int
		want           float64
	}{
		{"idle", healthyStats(2, 16), 0, 1, 2.0 / 11},
		{"zero-delay-floor", func() mockinference.Stats {
			s := healthyStats(2, 16)
			s.BaseDelayMS = 0
			s.WorkUnitDelayMS = 0
			return s
		}(), 0, 256, 2},
		{"active-work", func() mockinference.Stats {
			s := loadedStats(1, 0)
			s.Capacity = 2
			s.SimulatedGPUBusyPercent = 50
			s.ActiveWorkUnits = 8
			return s
		}(), 0, 4, 1.0 / 14},
		{"active-queued-and-local-work", func() mockinference.Stats {
			s := healthyStats(2, 16)
			s.ActiveRequests = 1
			s.ActiveWorkUnits = 8
			s.QueuedRequests = 1
			s.QueuedWorkUnits = 4
			s.SimulatedGPUBusyPercent = 50
			return s
		}(), 4, 4, 1.0 / 21},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateStats(tc.stats); err != nil {
				t.Fatal(err)
			}
			if got := backendWeight(tc.stats, tc.pending, tc.units); math.Abs(got-tc.want) > 1e-12 {
				t.Fatalf("weight=%g want=%g", got, tc.want)
			}
		})
	}
	maximum := healthyStats(256, 4096)
	maximum.MaxWorkUnits = 256
	maximum.BaseDelayMS = 1000
	maximum.WorkUnitDelayMS = 20
	maximum.ActiveRequests = 256
	maximum.ActiveWorkUnits = 256 * 256
	maximum.QueuedRequests = 4096
	maximum.QueuedWorkUnits = 4096 * 256
	maximum.SimulatedGPUBusyPercent = 100
	for _, units := range []int{1, 256} {
		weight := backendWeight(maximum, 128*256, units)
		if weight <= 0 || math.IsNaN(weight) || math.IsInf(weight, 0) {
			t.Fatalf("invalid extreme weight: %g", weight)
		}
	}
}

func TestWeightedSeededProbabilities(t *testing.T) {
	idle := func(capacity, base, perUnit int) mockinference.Stats {
		s := healthyStats(capacity, 16)
		s.BaseDelayMS = base
		s.WorkUnitDelayMS = perUnit
		return s
	}
	for _, tc := range []struct {
		name         string
		a, b         mockinference.Stats
		units        int
		probabilityA float64
	}{
		{"capacity", idle(1, 10, 0), idle(3, 10, 0), 1, 0.25},
		{"service-time", idle(2, 10, 0), idle(2, 30, 0), 1, 0.75},
		{"active-work", func() mockinference.Stats {
			s := idle(2, 10, 0)
			s.ActiveRequests = 1
			s.ActiveWorkUnits = 6
			s.SimulatedGPUBusyPercent = 50
			return s
		}(), idle(2, 10, 0), 1, 0.2},
		{"queued-work", func() mockinference.Stats { s := idle(2, 10, 0); s.QueuedRequests = 1; s.QueuedWorkUnits = 6; return s }(), idle(2, 10, 0), 1, 0.2},
		{"small-request", idle(2, 1, 10), idle(2, 20, 1), 1, 21.0 / 32},
		{"large-request", idle(2, 1, 10), idle(2, 20, 1), 16, 36.0 / 197},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoints := routingEndpoints(2)
			r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), Weighted)
			r.rng = rand.New(rand.NewPCG(17, 29))
			r.fetchStats = func(_ context.Context, e Endpoint) (mockinference.Stats, error) {
				if e == endpoints[0] {
					return tc.a, nil
				}
				return tc.b, nil
			}
			const draws = 1500
			countA := 0
			for i := 0; i < draws; i++ {
				// Retire each completed test request through a real refresh wave,
				// preserving constant observed load for this probability check.
				refreshRouter(t, r)
				e, complete, err := r.Select(tc.units)
				if err != nil {
					t.Fatal(err)
				}
				complete()
				if e == endpoints[0] {
					countA++
				}
			}
			fraction := float64(countA) / draws
			if math.Abs(fraction-tc.probabilityA) > 0.06 {
				t.Fatalf("seeded fraction=%g expected near %g", fraction, tc.probabilityA)
			}
			t.Logf("seed=(17,29) first-backend assignments=%d/%d expected probability=%.6f", countA, draws, tc.probabilityA)
		})
	}
}

func TestWeightedSeedReproducibleAcrossEndpointOrder(t *testing.T) {
	endpoints := routingEndpoints(3)
	reverse := slices.Clone(endpoints)
	slices.Reverse(reverse)
	a := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), Weighted)
	b := testRouter(t, sourceFunc(func() []Endpoint { return reverse }), Weighted)
	a.rng = rand.New(rand.NewPCG(31, 41))
	b.rng = rand.New(rand.NewPCG(31, 41))
	refreshRouter(t, a)
	refreshRouter(t, b)
	for i := 0; i < 60; i++ {
		units := 1 + i%16
		x, doneX, err := a.Select(units)
		if err != nil {
			t.Fatal(err)
		}
		y, doneY, err := b.Select(units)
		if err != nil {
			t.Fatal(err)
		}
		doneX()
		doneY()
		if x != y {
			t.Fatalf("same seed/state differed at draw %d: %s vs %s", i, x.ID(), y.ID())
		}
		slices.Reverse(reverse)
	}
}

func TestWeightedLocalWorkChangesSelection(t *testing.T) {
	endpoints := routingEndpoints(2)
	current := endpoints[:1]
	r := testRouter(t, sourceFunc(func() []Endpoint { return current }), Weighted)
	r.rng = rand.New(rand.NewPCG(17, 29))
	r.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) {
		s := healthyStats(2, 16)
		s.WorkUnitDelayMS = 0
		return s, nil
	}
	refreshRouter(t, r)
	_, held, err := r.Select(256)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	current = endpoints
	countA := 0
	for i := 0; i < 1000; i++ {
		refreshRouter(t, r)
		e, complete, err := r.Select(1)
		if err != nil {
			t.Fatal(err)
		}
		complete()
		if e == endpoints[0] {
			countA++
		}
	}
	// One large unacknowledged request on A gives A probability 1/130,
	// despite the backend's cached stats still claiming no active work.
	if countA > 40 {
		t.Fatalf("local work ignored: A chosen %d/1000 times", countA)
	}
	held()
	held()
	refreshRouter(t, r)
	for _, state := range r.states {
		if state.pending != 0 || state.pendingWork != 0 || state.inFlight != 0 {
			t.Fatal("weighted local-work reservation leaked")
		}
	}
}

func TestWeightedEligibilityAndFreshness(t *testing.T) {
	endpoints := routingEndpoints(2)
	for _, tc := range []struct {
		name    string
		edit    func(*mockinference.Stats)
		invalid bool
		units   int
	}{
		{"unready", func(s *mockinference.Stats) { s.Ready = false }, false, 1},
		{"invalid", func(s *mockinference.Stats) { s.Capacity = 0 }, true, 1},
		{"too-small", func(s *mockinference.Stats) { s.MaxWorkUnits = 1 }, false, 2},
		{"full", func(s *mockinference.Stats) {
			*s = healthyStats(1, 0)
			s.ActiveRequests = 1
			s.ActiveWorkUnits = 1
			s.SimulatedGPUBusyPercent = 100
		}, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), Weighted)
			r.fetchStats = func(_ context.Context, e Endpoint) (mockinference.Stats, error) {
				s := healthyStats(256, 16)
				s.BaseDelayMS = 0
				s.WorkUnitDelayMS = 0
				if e == endpoints[0] {
					tc.edit(&s)
				}
				return s, nil
			}
			if err := r.Refresh(context.Background()); (err != nil) != tc.invalid {
				t.Fatalf("stats refresh: %v", err)
			}
			for i := 0; i < 8; i++ {
				e, done, err := r.Select(tc.units)
				if err != nil {
					t.Fatal(err)
				}
				done()
				if e != endpoints[1] {
					t.Fatal("high weight bypassed eligibility")
				}
			}
		})
	}
	now := time.Now()
	current := endpoints
	r := testRouter(t, sourceFunc(func() []Endpoint { return current }), Weighted)
	r.now = func() time.Time { return now }
	if _, _, err := r.Select(1); !errors.Is(err, ErrNoEligibleBackend) {
		t.Fatal("missing stats admitted work")
	}
	refreshRouter(t, r)
	now = now.Add(time.Second)
	if r.Ready() {
		t.Fatal("expired weighted stats still ready")
	}
	if _, _, err := r.Select(1); !errors.Is(err, ErrNoEligibleBackend) {
		t.Fatal("expired weighted stats admitted work")
	}
	refreshRouter(t, r)
	if !r.Ready() {
		t.Fatal("weighted observations did not recover")
	}
	current = nil
	refreshRouter(t, r)
	if _, _, err := r.Select(1); !errors.Is(err, ErrNoEligibleBackend) {
		t.Fatal("zero candidates admitted work")
	}
}

func TestWeightedConcurrentReservations(t *testing.T) {
	endpoints := routingEndpoints(3)
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), Weighted)
	r.rng = rand.New(rand.NewPCG(43, 53))
	refreshRouter(t, r)
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for i := 0; i < 240; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, complete, err := r.Select(1)
			if err != nil {
				t.Error(err)
				return
			}
			accepted.Add(1)
			complete()
			complete()
		}()
	}
	wg.Wait()
	if accepted.Load() != 240 {
		t.Fatalf("accepted %d/240", accepted.Load())
	}
	r.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) { return healthyStats(1, 0), nil }
	refreshRouter(t, r)
	accepted.Store(0)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, complete, err := r.Select(1)
			if err == nil {
				accepted.Add(1)
				complete()
			} else if !errors.Is(err, ErrNoEligibleBackend) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 3 {
		t.Fatalf("weighted cached capacity oversubscribed: %d", accepted.Load())
	}
	refreshRouter(t, r)
	for _, state := range r.states {
		if state.pending != 0 || state.pendingWork != 0 || state.inFlight != 0 {
			t.Fatal("weighted completion leaked")
		}
	}
}

func TestWeightedHTTPWithRealMockStats(t *testing.T) {
	var endpoints []Endpoint
	for i := 0; i < 2; i++ {
		sim := mockinference.DefaultSimulation()
		sim.Concurrency = 1 + 3*i
		sim.BaseDelayMS = 1
		sim.WorkUnitDelayMS = 0
		mock, err := mockinference.NewWithSimulation(fmt.Sprintf("fake-gpu-%d", i), sim)
		if err != nil {
			t.Fatal(err)
		}
		backend := httptest.NewServer(mock)
		defer backend.Close()
		e := endpointFor(t, backend.URL)
		e.PodName = fmt.Sprintf("pod-%d", i)
		if i == 1 {
			e.PodUID = "uid-b"
		}
		endpoints = append(endpoints, e)
	}
	cfg := DefaultServerConfig()
	cfg.Policy = Weighted
	s, err := NewServer(sourceFunc(func() []Endpoint { return endpoints }), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.router.rng = rand.New(rand.NewPCG(59, 61))
	for i := 0; i < 12; i++ {
		refreshRouter(t, s.router)
		w := request(s, "POST", "/inference", `{"prompt":"weighted"}`)
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || body["response"] != "mock: weighted" || w.Header().Get("X-Routing-Policy") != Weighted {
			t.Fatalf("weighted HTTP: %d %s", w.Code, w.Body)
		}
		matched := false
		for i, e := range endpoints {
			if w.Header().Get("X-Inference-Backend") == e.ID() {
				matched = true
				if body["devices"] != fmt.Sprintf("fake-gpu-%d", i) {
					t.Fatal("weighted header disagrees with chosen pod")
				}
			}
		}
		if !matched {
			t.Fatal("weighted chose unknown backend")
		}
	}
}

func TestWeightedStartupConfiguration(t *testing.T) {
	source := sourceFunc(func() []Endpoint { return nil })
	if err := (Config{Port: 8080, Namespace: "models", BackendService: "mock", Policy: Weighted}).Validate(); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultServerConfig()
	cfg.Policy = Weighted
	s, err := NewServer(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.router.cfg.Policy != Weighted || DefaultServerConfig().Policy != RoundRobin || DefaultRoutingConfig().Policy != RoundRobin {
		t.Fatal("weighted configuration changed policy/default")
	}
}

func TestWeightedMaximumPoolAndSingleEligibleTail(t *testing.T) {
	endpoints := routingEndpoints(maxEndpoints)
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), Weighted)
	r.fetchStats = func(_ context.Context, e Endpoint) (mockinference.Stats, error) {
		s := healthyStats(1, 0)
		s.BaseDelayMS = 0
		s.WorkUnitDelayMS = 0
		s.Ready = e == endpoints[maxEndpoints-1]
		return s, nil
	}
	refreshRouter(t, r)
	e, complete, err := r.Select(256)
	if err != nil {
		t.Fatal(err)
	}
	complete()
	if e != endpoints[maxEndpoints-1] {
		t.Fatal("weighted maximum pool skipped its only eligible endpoint")
	}
	endpoints = routingEndpoints(maxEndpoints + 1)
	if err := r.Refresh(context.Background()); err == nil {
		t.Fatal("oversized weighted pool refreshed")
	}
	if _, _, err := r.Select(1); !errors.Is(err, ErrNoEligibleBackend) {
		t.Fatal("oversized weighted pool routed")
	}
}
