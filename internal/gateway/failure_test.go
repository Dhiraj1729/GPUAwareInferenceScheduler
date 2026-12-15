package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"
)

// Failure acceptance uses actual loopback HTTP for stats and inference. Only
// Kubernetes membership and time are controlled; no project cluster is touched.
func failureServer(t *testing.T, source EndpointSource, policy string, limit int, timeout time.Duration) *Server {
	t.Helper()
	cfg := DefaultServerConfig()
	cfg.Policy, cfg.MaxInFlight, cfg.RequestTimeout = policy, limit, timeout
	s, err := NewServer(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func failureWait(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(time.Millisecond)
	}
}

func failureReceive[T any](t *testing.T, ch <-chan T, description string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
		var zero T
		return zero
	}
}

func failureReservations(t *testing.T, s *Server, pending, inFlight int) {
	t.Helper()
	s.router.mu.Lock()
	defer s.router.mu.Unlock()
	gotPending, gotFlight := 0, 0
	for _, state := range s.router.states {
		gotPending += state.pending
		gotFlight += state.inFlight
	}
	if gotPending != pending || gotFlight != inFlight || len(s.slots) != inFlight {
		t.Fatalf("reservations pending=%d in-flight=%d gateway=%d; want %d/%d", gotPending, gotFlight, len(s.slots), pending, inFlight)
	}
}

func TestGatewayFailureForwardingMatrix(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		for _, scenario := range []struct {
			name   string
			status int
		}{
			{"backend_429", 429}, {"backend_503", 503}, {"backend_500", 500},
			{"header_timeout", 504}, {"body_timeout", 504}, {"connection_reset", 502}, {"truncated_body", 502},
			{"oversized_body", 502}, {"oversized_headers", 502}, {"redirect", 502},
		} {
			t.Run(policy+"/"+scenario.name, func(t *testing.T) {
				var fail atomic.Bool
				fail.Store(true)
				var posts, redirects atomic.Int32
				backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/stats" {
						_ = json.NewEncoder(w).Encode(healthyStats(1, 0))
						return
					}
					if r.URL.Path != "/inference" {
						redirects.Add(1)
						return
					}
					_, _ = io.Copy(io.Discard, r.Body)
					posts.Add(1)
					if !fail.Load() {
						_, _ = io.WriteString(w, `{"response":"recovered","devices":"fake"}`)
						return
					}
					switch scenario.name {
					case "header_timeout", "body_timeout":
						if scenario.name == "body_timeout" {
							w.WriteHeader(200)
							w.(http.Flusher).Flush()
						}
						<-r.Context().Done()
					case "connection_reset", "truncated_body":
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						if scenario.name == "truncated_body" {
							_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort")
						}
						_ = conn.Close()
					case "oversized_body":
						_, _ = io.WriteString(w, strings.Repeat("x", int(maxResponseBytes)+1))
					case "oversized_headers":
						w.Header().Set("X-Large", strings.Repeat("x", 32<<10))
						w.WriteHeader(200)
					case "redirect":
						w.Header().Set("Location", "/must-not-follow")
						w.WriteHeader(307)
					default:
						w.Header().Set("Retry-After", "2")
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(scenario.status)
						_, _ = io.WriteString(w, `{"error":"backend failure"}`)
					}
				}))
				t.Cleanup(backend.Close)
				e := endpointFor(t, backend.URL)
				s := failureServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), policy, 1, 200*time.Millisecond)
				refreshRouter(t, s.router)
				w := request(s, "POST", "/inference", `{"prompt":"failure"}`)
				if w.Code != scenario.status || posts.Load() != 1 || redirects.Load() != 0 {
					t.Fatalf("status=%d want=%d posts=%d redirects=%d", w.Code, scenario.status, posts.Load(), redirects.Load())
				}
				if w.Header().Get("X-Inference-Backend") != e.ID() || w.Header().Get("X-Routing-Policy") != policy {
					t.Fatal("failed dispatch lost backend/policy identity")
				}
				if strings.HasPrefix(scenario.name, "backend_") && (w.Header().Get("Retry-After") != "2" || w.Body.String() != `{"error":"backend failure"}`) {
					t.Fatal("backend error contract changed")
				}
				failureReservations(t, s, 1, 0)
				// Completion remains reserved until a subsequent successful stats
				// poll acknowledges it. Failure must not permit immediate replay.
				if request(s, "POST", "/inference", `{"prompt":"too early"}`).Code != 503 || posts.Load() != 1 {
					t.Fatal("completed dispatch was forgotten before stats refresh")
				}
				fail.Store(false)
				refreshRouter(t, s.router)
				failureReservations(t, s, 0, 0)
				if w := request(s, "POST", "/inference", `{"prompt":"recovery"}`); w.Code != 200 || posts.Load() != 2 {
					t.Fatalf("recovery status=%d posts=%d", w.Code, posts.Load())
				}
				refreshRouter(t, s.router)
				failureReservations(t, s, 0, 0)
			})
		}
	}
}

func TestGatewayFailureStatsExpiryAndRecovery(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		for _, mode := range []string{"http_error", "invalid_json", "missing_load", "oversized", "slow_headers", "slow_body", "unready"} {
			t.Run(policy+"/"+mode, func(t *testing.T) {
				var fail atomic.Bool
				var posts atomic.Int32
				backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/inference" {
						posts.Add(1)
						_, _ = io.WriteString(w, `{"response":"ok"}`)
						return
					}
					stats := healthyStats(1, 0)
					if fail.Load() {
						switch mode {
						case "http_error":
							w.WriteHeader(503)
							return
						case "invalid_json":
							_, _ = io.WriteString(w, `{`)
							return
						case "missing_load":
							_, _ = io.WriteString(w, `{"ready":true}`)
							return
						case "oversized":
							_, _ = io.WriteString(w, strings.Repeat("x", int(maxStatsBytes)+1))
							return
						case "slow_headers", "slow_body":
							if mode == "slow_body" {
								w.WriteHeader(200)
								w.(http.Flusher).Flush()
							}
							<-r.Context().Done()
							return
						case "unready":
							stats.Ready = false
						}
					}
					_ = json.NewEncoder(w).Encode(stats)
				}))
				t.Cleanup(backend.Close)
				e := endpointFor(t, backend.URL)
				s := failureServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), policy, 1, time.Second)
				s.router.cfg.StatsTimeout = 40 * time.Millisecond
				now := time.Now()
				s.router.now = func() time.Time { return now }
				if request(s, "POST", "/inference", `{"prompt":"no sample"}`).Code != 503 {
					t.Fatal("routed before first stats sample")
				}
				refreshRouter(t, s.router)
				fail.Store(true)
				now = now.Add(900 * time.Millisecond)
				err := s.router.Refresh(context.Background())
				if (err == nil) != (mode == "unready") {
					t.Fatalf("stats failure=%v mode=%s", err, mode)
				}
				wantReady := 200
				if mode == "unready" {
					wantReady = 503
				}
				if request(s, "GET", "/readyz", "").Code != wantReady {
					t.Fatal("still-fresh failed sample or explicit unready handled incorrectly")
				}
				now = now.Add(100 * time.Millisecond)
				if request(s, "GET", "/readyz", "").Code != 503 || request(s, "POST", "/inference", `{"prompt":"expired"}`).Code != 503 || posts.Load() != 0 {
					t.Fatal("failed stats renewed eligibility or dispatched inference")
				}
				fail.Store(false)
				refreshRouter(t, s.router)
				if request(s, "GET", "/readyz", "").Code != 200 || request(s, "POST", "/inference", `{"prompt":"recovered"}`).Code != 200 || posts.Load() != 1 {
					t.Fatal("backend did not recover after valid fresh stats")
				}
				refreshRouter(t, s.router)
				failureReservations(t, s, 0, 0)
			})
		}
	}
}

func TestGatewayFailureEndpointLossDuringDispatch(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		for _, loss := range []string{"unready", "terminating", "deleted"} {
			t.Run(policy+"/"+loss, func(t *testing.T) {
				started, release := make(chan struct{}), make(chan struct{})
				var once sync.Once
				unblock := func() { once.Do(func() { close(release) }) }
				var posts atomic.Int32
				backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/stats" {
						_ = json.NewEncoder(w).Encode(healthyStats(1, 0))
						return
					}
					_, _ = io.Copy(io.Discard, r.Body)
					if posts.Add(1) == 1 {
						close(started)
						select {
						case <-release:
						case <-r.Context().Done():
							return
						}
					}
					_, _ = io.WriteString(w, `{"response":"ok"}`)
				}))
				t.Cleanup(func() { unblock(); backend.Close() })
				e := endpointFor(t, backend.URL)
				slice := sliceFixture()
				slice.Ports[0].Port = &e.Port
				slice.Endpoints[0].Addresses = []string{e.Address}
				client := fake.NewClientset(slice)
				slices := client.DiscoveryV1().EndpointSlices("models")
				d := mustDiscovery(t, slices)
				refresh(t, d)
				s := failureServer(t, d, policy, 2, 2*time.Second)
				refreshRouter(t, s.router)
				done := make(chan *httptest.ResponseRecorder, 1)
				go func() { done <- request(s, "POST", "/inference", `{"prompt":"in flight"}`) }()
				failureReceive(t, started, "original dispatch")
				switch loss {
				case "unready":
					slice.Endpoints[0].Conditions.Ready = ptr.To(false)
				case "terminating":
					slice.Endpoints[0].Conditions.Terminating = ptr.To(true)
				case "deleted":
					if err := slices.Delete(context.Background(), slice.Name, metav1.DeleteOptions{}); err != nil {
						t.Fatal(err)
					}
				}
				if loss != "deleted" {
					if _, err := slices.Update(context.Background(), slice, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
				refresh(t, d)
				if request(s, "GET", "/readyz", "").Code != 503 || request(s, "POST", "/inference", `{"prompt":"lost"}`).Code != 503 || posts.Load() != 1 {
					t.Fatal("lost endpoint continued receiving new requests")
				}
				// Reuse the name/address but change the pod UID. Fresh membership
				// alone must never transfer the old incarnation's observations.
				slice.Endpoints[0].Conditions = discoveryv1.EndpointConditions{Ready: ptr.To(true)}
				slice.Endpoints[0].TargetRef.UID = "replacement-uid"
				if loss == "deleted" {
					if _, err := slices.Create(context.Background(), slice, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
				} else if _, err := slices.Update(context.Background(), slice, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
				refresh(t, d)
				if request(s, "POST", "/inference", `{"prompt":"unsampled replacement"}`).Code != 503 || posts.Load() != 1 {
					t.Fatal("replacement inherited old stats")
				}
				refreshRouter(t, s.router)
				w := request(s, "POST", "/inference", `{"prompt":"replacement"}`)
				if w.Code != 200 || !strings.Contains(w.Header().Get("X-Inference-Backend"), "/replacement-uid@") {
					t.Fatalf("replacement not independently eligible: %d %v", w.Code, w.Header())
				}
				unblock()
				original := failureReceive(t, done, "original response")
				if original.Code != 200 || original.Header().Get("X-Inference-Backend") != e.ID() {
					t.Fatal("membership removal aborted or relabeled an active dispatch")
				}
				refreshRouter(t, s.router)
				failureReservations(t, s, 0, 0)
				if len(s.router.states) != 1 || posts.Load() != 2 {
					t.Fatal("retired incarnation leaked state or dispatch was retried")
				}
			})
		}
	}
}

func TestGatewayFailureDiscoveryExpiryWithHealthyStats(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		t.Run(policy, func(t *testing.T) {
			backend := httptest.NewServer(mockinference.New("fake"))
			t.Cleanup(backend.Close)
			e := endpointFor(t, backend.URL)
			slice := sliceFixture()
			slice.Ports[0].Port = &e.Port
			slice.Endpoints[0].Addresses = []string{e.Address}
			fail := false
			d := mustDiscovery(t, listFunc(func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
				if fail {
					return nil, fmt.Errorf("API unavailable")
				}
				return &discoveryv1.EndpointSliceList{Items: []discoveryv1.EndpointSlice{*slice}}, nil
			}))
			now := time.Now()
			d.now = func() time.Time { return now }
			refresh(t, d)
			s := failureServer(t, d, policy, 1, time.Second)
			s.router.now = func() time.Time { return now }
			refreshRouter(t, s.router)
			fail = true
			now = now.Add(4900 * time.Millisecond)
			if err := d.Refresh(context.Background()); err == nil {
				t.Fatal("expected discovery failure")
			}
			refreshRouter(t, s.router) // Deliberately keep /stats fresh.
			if request(s, "GET", "/readyz", "").Code != 200 {
				t.Fatal("still-fresh discovery cache discarded")
			}
			now = now.Add(100 * time.Millisecond)
			if request(s, "GET", "/readyz", "").Code != 503 || request(s, "POST", "/inference", `{"prompt":"expired discovery"}`).Code != 503 {
				t.Fatal("healthy stats extended expired Kubernetes discovery")
			}
			fail = false
			refresh(t, d)
			if request(s, "GET", "/readyz", "").Code != 503 {
				t.Fatal("rejoined member reused observations from before discovery expiry")
			}
			refreshRouter(t, s.router)
			if request(s, "POST", "/inference", `{"prompt":"recovered"}`).Code != 200 {
				t.Fatal("discovery did not recover")
			}
		})
	}
}

func TestGatewayFailurePartialPoolRemainsAvailable(t *testing.T) {
	for _, policy := range []string{RoundRobin, LeastQueue, Weighted} {
		t.Run(policy, func(t *testing.T) {
			var unavailable atomic.Bool
			var badPosts, goodPosts atomic.Int32
			backend := func(bad bool, posts *atomic.Int32) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/stats" {
						if bad && unavailable.Load() {
							w.WriteHeader(503)
							return
						}
						_ = json.NewEncoder(w).Encode(healthyStats(2, 16))
						return
					}
					posts.Add(1)
					_, _ = io.WriteString(w, `{"response":"ok"}`)
				}))
			}
			bad, good := backend(true, &badPosts), backend(false, &goodPosts)
			t.Cleanup(bad.Close)
			t.Cleanup(good.Close)
			a, b := endpointFor(t, bad.URL), endpointFor(t, good.URL)
			b.PodName, b.PodUID = "pod-b", "uid-b"
			current := []Endpoint{a, b}
			s := failureServer(t, sourceFunc(func() []Endpoint { return current }), policy, 1, time.Second)
			now := time.Now()
			s.router.now = func() time.Time { return now }
			refreshRouter(t, s.router)
			unavailable.Store(true)
			now = now.Add(time.Second)
			if err := s.router.Refresh(context.Background()); err == nil {
				t.Fatal("expected one failed backend poll")
			}
			for i := 0; i < 12; i++ {
				w := request(s, "POST", "/inference", `{"prompt":"degraded pool"}`)
				if w.Code != 200 || w.Header().Get("X-Inference-Backend") != b.ID() {
					t.Fatalf("healthy member lost availability: %d %v", w.Code, w.Header())
				}
			}
			if badPosts.Load() != 0 || goodPosts.Load() != 12 || request(s, "GET", "/readyz", "").Code != 200 {
				t.Fatal("stale member selected or degraded pool marked unready")
			}
			unavailable.Store(false)
			refreshRouter(t, s.router)
			// Restrict membership to the recovered backend to prove it can
			// actually serve again without probabilistic selection assertions.
			current = []Endpoint{a}
			if request(s, "POST", "/inference", `{"prompt":"recovered member"}`).Code != 200 || badPosts.Load() != 1 {
				t.Fatal("failed member could not rejoin after valid stats")
			}
		})
	}
}
