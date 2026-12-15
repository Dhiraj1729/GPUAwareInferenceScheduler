package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

func TestGatewayFailureOverloadCancellationAndRecovery(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		t.Run(policy, func(t *testing.T) {
			sim := mockinference.DefaultSimulation()
			sim.Concurrency, sim.QueueCapacity = 1, 0
			sim.BaseDelayMS, sim.WorkUnitDelayMS = 1000, 0
			mock, err := mockinference.NewWithSimulation("fake", sim)
			if err != nil {
				t.Fatal(err)
			}
			var posts atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/inference" {
					posts.Add(1)
				}
				mock.ServeHTTP(w, r)
			}))
			t.Cleanup(backend.Close)
			e := endpointFor(t, backend.URL)
			s := failureServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), policy, 1, 2*time.Second)
			refreshRouter(t, s.router)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(`{"prompt":"cancel me"}`)).WithContext(ctx))
				done <- w
			}()
			failureWait(t, "active mock request", func() bool { return mock.Stats().ActiveRequests == 1 })
			var wg sync.WaitGroup
			for i := 0; i < 32; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					w := request(s, "POST", "/inference", `{"prompt":"overload"}`)
					if w.Code != 429 || w.Header().Get("Retry-After") != "1" {
						t.Errorf("gateway overload: %d %v", w.Code, w.Header())
					}
				}()
			}
			wg.Wait()
			if posts.Load() != 1 || mock.Stats().QueuedRequests != 0 || request(s, "GET", "/readyz", "").Code != 200 {
				t.Fatal("global overload queued/dispatched work or changed readiness")
			}
			cancel()
			if w := failureReceive(t, done, "canceled request"); w.Code != 504 {
				t.Fatalf("cancellation: %d", w.Code)
			}
			failureWait(t, "backend cancellation cleanup", func() bool { return mock.Stats().ActiveRequests == 0 })
			if mock.Stats().CanceledRequests != 1 {
				t.Fatal("cancellation did not reach the actual mock")
			}
			failureReservations(t, s, 1, 0)
			refreshRouter(t, s.router)
			failureReservations(t, s, 0, 0)

			// Another caller fills the backend AFTER the gateway's idle sample.
			// The backend remains authoritative and can still reject with 429.
			directCtx, directCancel := context.WithCancel(context.Background())
			defer directCancel()
			directDone := make(chan error, 1)
			client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
			defer client.CloseIdleConnections()
			go func() {
				r, err := http.NewRequestWithContext(directCtx, "POST", backend.URL+"/inference", strings.NewReader(`{"prompt":"external load"}`))
				if err == nil {
					var response *http.Response
					response, err = client.Do(r)
					if response != nil {
						response.Body.Close()
					}
				}
				directDone <- err
			}()
			failureWait(t, "external backend load", func() bool { return mock.Stats().ActiveRequests == 1 })
			w := request(s, "POST", "/inference", `{"prompt":"backend overload"}`)
			if w.Code != 429 || w.Header().Get("Retry-After") != "1" || posts.Load() != 3 || mock.Stats().RejectedRequests != 1 {
				t.Fatalf("backend overload: status=%d posts=%d stats=%+v", w.Code, posts.Load(), mock.Stats())
			}
			refreshRouter(t, s.router)
			if request(s, "POST", "/inference", `{"prompt":"known full"}`).Code != 503 || posts.Load() != 3 {
				t.Fatal("known-full backend was dispatched another request")
			}
			directCancel()
			if err := failureReceive(t, directDone, "external cancellation"); err == nil {
				t.Fatal("external request finished before cancellation")
			}
			failureWait(t, "external capacity recovery", func() bool { return mock.Stats().ActiveRequests == 0 })
			refreshRouter(t, s.router)
			failureReservations(t, s, 0, 0)
			if w := request(s, "POST", "/inference", `{"prompt":"recovered"}`); w.Code != 200 || posts.Load() != 4 {
				t.Fatalf("post-cancellation recovery: %d posts=%d", w.Code, posts.Load())
			}
			refreshRouter(t, s.router)
			failureReservations(t, s, 0, 0)
		})
	}
}

func TestGatewayFailureShutdownWithActiveRequestAndStatsPoll(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		for _, expires := range []bool{false, true} {
			name := "drain"
			if expires {
				name = "request_deadline"
			}
			t.Run(policy+"/"+name, func(t *testing.T) {
				started, statsStarted, statsStopped, canceled := make(chan struct{}), make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
				release := make(chan struct{})
				var releaseOnce sync.Once
				unblock := func() { releaseOnce.Do(func() { close(release) }) }
				var blockStats atomic.Bool
				var activeStats atomic.Int32
				backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/stats" {
						if blockStats.Load() {
							activeStats.Add(1)
							defer activeStats.Add(-1)
							select {
							case statsStarted <- struct{}{}:
							default:
							}
							<-r.Context().Done()
							select {
							case statsStopped <- struct{}{}:
							default:
							}
							return
						}
						_ = json.NewEncoder(w).Encode(healthyStats(1, 0))
						return
					}
					_, _ = io.Copy(io.Discard, r.Body)
					close(started)
					select {
					case <-release:
						_, _ = io.WriteString(w, `{"response":"drained"}`)
					case <-r.Context().Done():
						close(canceled)
					}
				}))
				t.Cleanup(func() { unblock(); backend.Close() })
				e := endpointFor(t, backend.URL)
				timeout := 2 * time.Second
				if expires {
					timeout = 200 * time.Millisecond
				}
				s := failureServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), policy, 1, timeout)
				refreshRouter(t, s.router)
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				blockStats.Store(true)
				served := make(chan error, 1)
				go func() { served <- s.Serve(ctx, listener) }()
				failureReceive(t, statsStarted, "blocked stats poll")
				client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
				defer client.CloseIdleConnections()
				address := "http://" + listener.Addr().String()
				result := make(chan int, 1)
				go func() {
					response, err := client.Post(address+"/inference", "application/json", strings.NewReader(`{"prompt":"shutdown"}`))
					if err != nil {
						result <- 0
						return
					}
					_, _ = io.Copy(io.Discard, response.Body)
					response.Body.Close()
					result <- response.StatusCode
				}()
				failureReceive(t, started, "active inference")
				cancel()
				failureWait(t, "shutdown admission stop", s.stopping.Load)
				if request(s, "GET", "/readyz", "").Code != 503 || request(s, "POST", "/inference", `{"prompt":"late"}`).Code != 503 {
					t.Fatal("shutdown accepted new work")
				}
				failureReceive(t, statsStopped, "stats cancellation on shutdown")
				want := 200
				if expires {
					want = 504
				} else {
					select {
					case <-canceled:
						t.Fatal("shutdown canceled inference before its drain deadline")
					default:
					}
					unblock()
				}
				if status := failureReceive(t, result, "drained HTTP response"); status != want {
					t.Fatalf("shutdown returned %d want %d", status, want)
				}
				if expires {
					failureReceive(t, canceled, "upstream deadline cancellation")
				}
				if err := failureReceive(t, served, "gateway exit"); err != nil {
					t.Fatal(err)
				}
				failureWait(t, "backend stats handler exit", func() bool { return activeStats.Load() == 0 })
				if activeStats.Load() != 0 || len(s.slots) != 0 || !s.router.closed {
					t.Fatal("shutdown leaked stats workers, request slots or router lifecycle")
				}
				if response, err := client.Get(address + "/healthz"); err == nil {
					response.Body.Close()
					t.Fatal("shutdown left the HTTP listener open")
				}
			})
		}
	}
}

func TestGatewayFailureRejectedInputDoesNotReserveBackend(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		t.Run(policy, func(t *testing.T) {
			var posts atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/stats" {
					stats := healthyStats(1, 0)
					stats.MaxWorkUnits = 1
					_ = json.NewEncoder(w).Encode(stats)
					return
				}
				posts.Add(1)
				_, _ = io.WriteString(w, `{"response":"ok"}`)
			}))
			t.Cleanup(backend.Close)
			e := endpointFor(t, backend.URL)
			s := failureServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), policy, 1, time.Second)
			refreshRouter(t, s.router)
			for _, tc := range []struct {
				body   string
				status int
			}{
				{`{"prompt":""}`, 400}, {`{"prompt":"valid","extra":1}`, 400},
				{strings.Repeat("x", int(mockinference.MaxBodyBytes)+1), 413},
				{`{"prompt":"` + strings.Repeat("x", 257) + `"}`, 503},
			} {
				if w := request(s, "POST", "/inference", tc.body); w.Code != tc.status {
					t.Fatalf("rejected input: %d want %d", w.Code, tc.status)
				}
				failureReservations(t, s, 0, 0)
			}
			if posts.Load() != 0 || request(s, "POST", "/inference", `{"prompt":"valid"}`).Code != 200 || posts.Load() != 1 {
				t.Fatal("invalid input reached a backend or exhausted subsequent admission")
			}
		})
	}
}

func TestGatewayFailureBoundedStatsWorkersExit(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		t.Run(policy, func(t *testing.T) {
			var active, maximum, calls atomic.Int32
			started := make(chan struct{}, 8)
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/stats" {
					t.Errorf("unexpected worker request: %s %s", r.Method, r.URL)
				}
				calls.Add(1)
				n := active.Add(1)
				defer active.Add(-1)
				for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
				}
				select {
				case started <- struct{}{}:
				default:
				}
				<-r.Context().Done()
			}))
			t.Cleanup(backend.Close)
			address := endpointFor(t, backend.URL)
			endpoints := routingEndpoints(24)
			for i := range endpoints {
				endpoints[i].Address, endpoints[i].Port = address.Address, address.Port
			}
			cfg := DefaultRoutingConfig()
			cfg.Policy, cfg.StatsTimeout = policy, 900*time.Millisecond
			r, err := NewRouter(sourceFunc(func() []Endpoint { return endpoints }), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			go func() { defer close(done); r.Run(ctx) }()
			for i := 0; i < cfg.Workers; i++ {
				failureReceive(t, started, "bounded stats worker start")
			}
			cancel()
			failureReceive(t, done, "stats poller exit")
			failureWait(t, "all backend stats requests canceled", func() bool { return active.Load() == 0 })
			if maximum.Load() != 8 || calls.Load() != 8 || r.Ready() {
				t.Fatalf("worker bound/exit: maximum=%d calls=%d ready=%v", maximum.Load(), calls.Load(), r.Ready())
			}
		})
	}
}
