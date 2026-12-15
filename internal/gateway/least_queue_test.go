package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

func loadedStats(active, queued int) mockinference.Stats {
	s := healthyStats(8, 16)
	s.ActiveRequests, s.ActiveWorkUnits = active, active
	s.QueuedRequests, s.QueuedWorkUnits = queued, queued
	s.SimulatedGPUBusyPercent = 100 * float64(active) / float64(s.Capacity)
	return s
}

func TestLeastQueueUsesOutstandingRequestCount(t *testing.T) {
	endpoints := routingEndpoints(2)
	for _, tc := range []struct {
		name string
		a, b mockinference.Stats
		want int
	}{
		{"queued-load", loadedStats(0, 4), loadedStats(0, 1), 1},
		{"active-load", loadedStats(3, 0), loadedStats(1, 0), 1},
		{"active-plus-queued", loadedStats(3, 0), loadedStats(0, 2), 1},
		{"equal-total-rotates", loadedStats(2, 0), loadedStats(0, 2), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), LeastQueue)
			r.fetchStats = func(_ context.Context, e Endpoint) (mockinference.Stats, error) {
				if e == endpoints[0] {
					return tc.a, nil
				}
				return tc.b, nil
			}
			refreshRouter(t, r)
			e, done, err := r.Select(1)
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			if e != endpoints[tc.want] {
				t.Fatalf("got %s want %s", e.ID(), endpoints[tc.want].ID())
			}
		})
	}
	// Size/work duration and relative capacity do not normalize the score.
	// A has one large request and less capacity; B has two tiny requests.
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), LeastQueue)
	r.fetchStats = func(_ context.Context, e Endpoint) (mockinference.Stats, error) {
		if e == endpoints[0] {
			s := healthyStats(2, 16)
			s.ActiveRequests = 1
			s.ActiveWorkUnits = 256
			s.SimulatedGPUBusyPercent = 50
			s.BaseDelayMS = 1000
			return s, nil
		}
		return loadedStats(2, 0), nil
	}
	refreshRouter(t, r)
	e, done, err := r.Select(256)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if e != endpoints[0] {
		t.Fatal("least queue ranked work units, delay or utilization instead of request count")
	}
}

func TestLeastQueuePendingDispatchesAndRotatingTies(t *testing.T) {
	endpoints := routingEndpoints(3)
	current := slices.Clone(endpoints)
	r := testRouter(t, sourceFunc(func() []Endpoint { return slices.Clone(current) }), LeastQueue)
	refreshRouter(t, r)
	for i := 0; i < 9; i++ {
		e, done, err := r.Select(1)
		if err != nil {
			t.Fatal(err)
		}
		done()
		done()
		if e != endpoints[i%3] {
			t.Fatalf("cached idle sample caused first-pod bias at %d: %s", i, e.ID())
		}
		slices.Reverse(current)
	}
	// Refresh between requests so reservations no longer force a different
	// winner. Equal observed counts must still rotate, rather than favor pod 0.
	for i := 0; i < 6; i++ {
		refreshRouter(t, r)
		e, done, err := r.Select(1)
		if err != nil {
			t.Fatal(err)
		}
		done()
		if e != endpoints[i%3] {
			t.Fatalf("equal-score tie bias after refresh: got %s want %s", e.ID(), endpoints[i%3].ID())
		}
	}
	// Retire completions, then verify ties still resume after the last identity.
	refreshRouter(t, r)
	e, done, err := r.Select(1)
	if err != nil {
		t.Fatal(err)
	}
	done()
	if e != endpoints[0] {
		t.Fatal("tie cursor reset unexpectedly")
	}
	current = slices.Clone(endpoints[1:])
	refreshRouter(t, r)
	e, done, err = r.Select(1)
	if err != nil {
		t.Fatal(err)
	}
	done()
	if e != endpoints[1] {
		t.Fatal("removal did not preserve tie rotation")
	}
}

func TestLeastQueueSkipsIneligibleBackends(t *testing.T) {
	endpoints := routingEndpoints(2)
	for _, tc := range []struct {
		name   string
		edit   func(*mockinference.Stats)
		failed bool
		units  int
	}{
		{"unready", func(s *mockinference.Stats) { s.Ready = false }, false, 1},
		{"invalid", func(s *mockinference.Stats) { s.ActiveRequests = -1 }, true, 1},
		{"too-small", func(s *mockinference.Stats) { s.MaxWorkUnits = 1 }, false, 2},
		{"full", func(s *mockinference.Stats) {
			*s = healthyStats(1, 0)
			s.ActiveRequests = 1
			s.ActiveWorkUnits = 1
			s.SimulatedGPUBusyPercent = 100
		}, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), LeastQueue)
			r.fetchStats = func(_ context.Context, e Endpoint) (mockinference.Stats, error) {
				if e == endpoints[0] {
					s := healthyStats(8, 16)
					tc.edit(&s)
					return s, nil
				}
				return loadedStats(3, 4), nil
			}
			err := r.Refresh(context.Background())
			if (err != nil) != tc.failed {
				t.Fatalf("unexpected refresh error: %v", err)
			}
			e, done, err := r.Select(tc.units)
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			if e != endpoints[1] {
				t.Fatal("ineligible lower-count pod selected")
			}
		})
	}
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), LeastQueue)
	if _, _, err := r.Select(1); !errors.Is(err, ErrNoEligibleBackend) {
		t.Fatal("least queue routed before any stats sample")
	}
	now := time.Now()
	r.now = func() time.Time { return now }
	refreshRouter(t, r)
	now = now.Add(time.Second)
	if r.Ready() {
		t.Fatal("stale stats still ready")
	}
	if _, _, err := r.Select(1); !errors.Is(err, ErrNoEligibleBackend) {
		t.Fatal("stale least-queue stats admitted work")
	}
	refreshRouter(t, r)
	if !r.Ready() {
		t.Fatal("least queue did not recover after stats refresh")
	}
}

func TestLeastQueueConcurrentReservations(t *testing.T) {
	endpoints := routingEndpoints(3)
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }), LeastQueue)
	r.fetchStats = func(_ context.Context, e Endpoint) (mockinference.Stats, error) {
		s := healthyStats(256, 0)
		if e == endpoints[0] {
			s.ActiveRequests = 6
			s.ActiveWorkUnits = 6
			s.SimulatedGPUBusyPercent = 100 * 6.0 / 256
		}
		return s, nil
	}
	refreshRouter(t, r)
	var counts [3]atomic.Int32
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
			defer done()
			for i, candidate := range endpoints {
				if e == candidate {
					counts[i].Add(1)
					return
				}
			}
			t.Error("unknown selected endpoint")
		}()
	}
	wg.Wait()
	// Equalize total outstanding work, not the number of new assignments:
	// pod A starts with 6, so it gets 76; B/C get 82 each, ending at 82.
	for i, want := range []int32{76, 82, 82} {
		if got := counts[i].Load(); got != want {
			t.Fatalf("backend %d got %d want %d", i, got, want)
		}
	}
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
		t.Fatalf("concurrent selections oversubscribed cached capacity: %d", accepted.Load())
	}
	refreshRouter(t, r)
	for _, state := range r.states {
		if state.pending != 0 || state.pendingWork != 0 || state.inFlight != 0 {
			t.Fatal("reservations leaked after completions/refresh")
		}
	}
}

func TestLeastQueueForwardsToLessLoadedRealMock(t *testing.T) {
	var endpoints []Endpoint
	mocks := make([]*mockinference.Server, 2)
	for i := range mocks {
		sim := mockinference.DefaultSimulation()
		sim.Concurrency = 1
		sim.QueueCapacity = 4
		sim.BaseDelayMS = 1000
		sim.WorkUnitDelayMS = 0
		mock, err := mockinference.NewWithSimulation(fmt.Sprintf("fake-gpu-%d", i), sim)
		if err != nil {
			t.Fatal(err)
		}
		mocks[i] = mock
		backend := httptest.NewServer(mock)
		defer backend.Close()
		e := endpointFor(t, backend.URL)
		e.PodName = fmt.Sprintf("pod-%d", i)
		if i == 1 {
			e.PodUID = "uid-b"
		}
		endpoints = append(endpoints, e)
	}
	// Hold real work on A so its actual /stats reports one active request.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	busyDone := make(chan struct{})
	go func() {
		defer close(busyDone)
		mocks[0].ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/inference", strings.NewReader(`{"prompt":"busy"}`)).WithContext(ctx))
	}()
	deadline := time.Now().Add(time.Second)
	for mocks[0].Stats().ActiveRequests != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if mocks[0].Stats().ActiveRequests != 1 {
		t.Fatal("test load did not start")
	}
	cfg := DefaultServerConfig()
	cfg.Policy = LeastQueue
	s, err := NewServer(sourceFunc(func() []Endpoint { return endpoints }), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	refreshRouter(t, s.router)
	// Cancel A after sampling to retain a deterministic, measured busy snapshot
	// while keeping this correctness check fast. B will still be chosen.
	cancel()
	<-busyDone
	w := request(s, "POST", "/inference", `{"prompt":"least queue"}`)
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || body["devices"] != "fake-gpu-1" || body["response"] != "mock: least queue" || w.Header().Get("X-Inference-Backend") != endpoints[1].ID() || w.Header().Get("X-Routing-Policy") != LeastQueue {
		t.Fatalf("least-queue forwarding: %d %s %v", w.Code, w.Body, w.Header())
	}
}

func TestLeastQueueFailureAndCancellationRetireOnce(t *testing.T) {
	for _, cancelRequest := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelRequest), func(t *testing.T) {
			started := make(chan struct{})
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if cancelRequest {
					close(started)
					<-r.Context().Done()
					return
				}
				w.WriteHeader(503)
				_, _ = io.WriteString(w, `{"error":"unavailable"}`)
			}))
			defer backend.Close()
			e := endpointFor(t, backend.URL)
			cfg := DefaultServerConfig()
			cfg.Policy = LeastQueue
			s := testServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), cfg)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(`{"prompt":"test"}`)).WithContext(ctx))
				done <- w
			}()
			if cancelRequest {
				select {
				case <-started:
					cancel()
				case <-time.After(time.Second):
					t.Fatal("upstream not started")
				}
			}
			select {
			case w := <-done:
				want := 503
				if cancelRequest {
					want = 504
				}
				if w.Code != want || w.Header().Get("X-Routing-Policy") != LeastQueue {
					t.Fatalf("status=%d want=%d", w.Code, want)
				}
			case <-time.After(time.Second):
				t.Fatal("request did not finish")
			}
			state := s.router.states[e.ID()]
			if state.inFlight != 0 || state.pending != 1 || state.completed != 1 {
				t.Fatalf("completion counted incorrectly: %+v", state)
			}
			refreshRouter(t, s.router)
			if state.pending != 0 || state.completed != 0 || state.pendingWork != 0 {
				t.Fatal("failure/cancellation reservation leaked")
			}
		})
	}
}

func TestLeastQueueStartupConfiguration(t *testing.T) {
	source := sourceFunc(func() []Endpoint { return nil })
	for _, policy := range []string{RoundRobin, LeastQueue, ""} {
		if err := (Config{Port: 8080, Namespace: "models", BackendService: "mock", Policy: policy}).Validate(); err != nil {
			t.Fatal(err)
		}
		cfg := DefaultServerConfig()
		cfg.Policy = policy
		s, err := NewServer(source, cfg)
		if err != nil {
			t.Fatal(err)
		}
		want := policy
		if want == "" {
			want = RoundRobin
		}
		if s.router.cfg.Policy != want {
			t.Fatalf("policy changed: got %s want %s", s.router.cfg.Policy, want)
		}
		s.Close()
	}
	if DefaultServerConfig().Policy != RoundRobin || DefaultRoutingConfig().Policy != RoundRobin {
		t.Fatal("least queue silently changed the default")
	}
}
