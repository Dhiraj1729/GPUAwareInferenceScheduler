package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"
)

type sourceFunc func() []Endpoint

func (f sourceFunc) Endpoints() []Endpoint { return f() }

func endpointFor(t *testing.T, address string) Endpoint {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return Endpoint{Namespace: "models", PodName: "pod-a", PodUID: "uid-a", Address: host, Port: int32(n)}
}

func testServer(t *testing.T, source EndpointSource, cfg ServerConfig) *Server {
	t.Helper()
	s, err := NewServer(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	// Forwarding-only tests isolate routing I/O. Integration tests below restore
	// the real GET /stats path against actual mock servers.
	s.router.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) { return healthyStats(2, 16), nil }
	if err := s.router.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func request(s *Server, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestGatewayDiscoveryToMockBackends(t *testing.T) {
	backendA := httptest.NewServer(mockinference.New("fake-gpu-A"))
	defer backendA.Close()
	backendB := httptest.NewServer(mockinference.New("fake-gpu-B"))
	defer backendB.Close()
	a, b := endpointFor(t, backendA.URL), endpointFor(t, backendB.URL)
	b.PodName = "pod-b"
	b.PodUID = "uid-b"
	sliceA, sliceB := sliceFixture(), sliceFixture()
	sliceA.Ports[0].Port = &a.Port
	sliceA.Endpoints[0].Addresses = []string{a.Address}
	sliceB.Name = "mock-b"
	sliceB.Ports[0].Port = &b.Port
	sliceB.Endpoints[0].Addresses = []string{b.Address}
	sliceB.Endpoints[0].TargetRef.Name = b.PodName
	sliceB.Endpoints[0].TargetRef.UID = b.PodUID
	// A Service exists but its ClusterIP/port is deliberately unusable. The
	// gateway only lists EndpointSlices and contacts the selected pod socket.
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "mock", Namespace: "models"}, Spec: corev1.ServiceSpec{ClusterIP: "192.0.2.1", Ports: []corev1.ServicePort{{Port: 9}}}}
	client := fake.NewClientset(service, sliceA, sliceB)
	d := mustDiscovery(t, client.DiscoveryV1().EndpointSlices("models"))
	refresh(t, d)
	s := testServer(t, d, DefaultServerConfig())
	s.router.fetchStats = s.router.getStats
	if err := s.router.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertResponse := func(device string, selected Endpoint) {
		t.Helper()
		w := request(s, "POST", "/inference", `{"prompt":"hello"}`)
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || body["response"] != "mock: hello" || body["devices"] != device || w.Header().Get("X-Inference-Backend") != selected.ID() || w.Header().Get("X-Routing-Policy") != RoundRobin {
			t.Fatalf("direct forwarding: %d %s %v", w.Code, w.Body, w.Header())
		}
	}
	assertResponse("fake-gpu-A", a)
	sliceA.Endpoints[0].Conditions.Ready = ptr.To(false)
	if _, err := client.DiscoveryV1().EndpointSlices("models").Update(context.Background(), sliceA, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	refresh(t, d)
	assertResponse("fake-gpu-B", b)
	if err := client.DiscoveryV1().EndpointSlices("models").Delete(context.Background(), sliceB.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	refresh(t, d)
	if w := request(s, "POST", "/inference", `{"prompt":"empty pool"}`); w.Code != 503 {
		t.Fatalf("empty pool: %d", w.Code)
	}
	if w := request(s, "GET", "/readyz", ""); w.Code != 503 {
		t.Fatal("empty gateway still ready")
	}
	for _, action := range client.Actions() {
		if action.GetResource().Resource != "endpointslices" || action.GetNamespace() != "models" {
			t.Fatalf("unexpected Kubernetes access: %+v", action)
		}
	}
}

func TestGatewayHTTPValidationAndNoBackend(t *testing.T) {
	s := testServer(t, sourceFunc(func() []Endpoint { return nil }), DefaultServerConfig())
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/healthz", "", 200}, {"GET", "/readyz", "", 503}, {"GET", "/inference", "", 405}, {"POST", "/readyz", "", 405}, {"GET", "/missing", "", 404},
		{"POST", "/inference", `{`, 400}, {"POST", "/inference", `null`, 400}, {"POST", "/inference", `{"prompt":" "}`, 400},
		{"POST", "/inference", `{"prompt":"hi","extra":true}`, 400}, {"POST", "/inference", `{"prompt":"hi"}{}`, 400},
		{"POST", "/inference", strings.Repeat("x", int(mockinference.MaxBodyBytes)+1), 413}, {"POST", "/inference", `{"prompt":"hi"}`, 503},
	} {
		w := request(s, tc.method, tc.path, tc.body)
		if w.Code != tc.status || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s %s: %d want %d", tc.method, tc.path, w.Code, tc.status)
		}
		if tc.status == 405 && w.Header().Get("Allow") == "" {
			t.Fatal("missing Allow")
		}
	}
	s.Close()
	if request(s, "POST", "/inference", `{"prompt":"late"}`).Code != 503 {
		t.Fatal("closed gateway accepted work")
	}
}

func TestGatewayPropagatesBackendStatusAndBoundsResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   int
	}{
		{"overloaded", 429, `{"error":"full"}`, 429}, {"unready", 503, `{"error":"shutdown"}`, 503},
		{"backend-error", 500, `{"error":"failed"}`, 500}, {"response-limit", 200, strings.Repeat("x", int(maxResponseBytes)+1), 502},
		{"response-boundary", 200, strings.Repeat("x", int(maxResponseBytes)), 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer backend.Close()
			e := endpointFor(t, backend.URL)
			s := testServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), DefaultServerConfig())
			w := request(s, "POST", "/inference", `{"prompt":"hello"}`)
			if w.Code != tc.want || calls.Load() != 1 {
				t.Fatalf("status/retry: %d calls=%d", w.Code, calls.Load())
			}
			if tc.want == tc.status && (w.Body.String() != tc.body || w.Header().Get("Retry-After") != "2") {
				t.Fatal("backend contract not preserved")
			}
		})
	}
}

func TestGatewayRejectsRedirectsAndDoesNotLeakHeaders(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalls.Add(1) }))
	defer target.Close()
	var received atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.Method != "POST" || r.URL.Path != "/inference" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Internal") != "" || r.Header.Get("Idempotency-Key") != "" || r.Host == "malicious.example" {
			t.Errorf("leaked request headers or URL: %+v", r)
		}
		w.Header().Set("Location", target.URL)
		w.WriteHeader(307)
	}))
	defer backend.Close()
	e := endpointFor(t, backend.URL)
	s := testServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), DefaultServerConfig())
	r := httptest.NewRequest("POST", "/inference?backend=malicious", strings.NewReader(`{"prompt":"hi"}`))
	r.Host = "malicious.example"
	r.Header.Set("Authorization", "Bearer secret")
	r.Header.Set("Cookie", "session=secret")
	r.Header.Set("Connection", "X-Internal")
	r.Header.Set("X-Internal", "secret")
	r.Header.Set("Idempotency-Key", "no-retry")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 502 || targetCalls.Load() != 0 || received.Load() != 1 || w.Header().Get("Location") != "" {
		t.Fatal("redirect followed or POST retried")
	}
}

func TestGatewayConnectionFailureAndTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e := endpointFor(t, "http://"+listener.Addr().String())
	_ = listener.Close()
	s := testServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), DefaultServerConfig())
	if w := request(s, "POST", "/inference", `{"prompt":"hello"}`); w.Code != 502 {
		t.Fatalf("connection failure: %d", w.Code)
	}
	for _, flushHeaders := range []bool{false, true} {
		t.Run(strconv.FormatBool(flushHeaders), func(t *testing.T) {
			var calls atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				calls.Add(1)
				if flushHeaders {
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}))
			defer backend.Close()
			e := endpointFor(t, backend.URL)
			cfg := DefaultServerConfig()
			cfg.RequestTimeout = 30 * time.Millisecond
			s := testServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), cfg)
			if w := request(s, "POST", "/inference", `{"prompt":"slow"}`); w.Code != 504 || calls.Load() != 1 {
				t.Fatalf("timeout status=%d calls=%d", w.Code, calls.Load())
			}
		})
	}
}

func TestGatewayCancellationAndAdmissionLimit(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer backend.Close()
	e := endpointFor(t, backend.URL)
	cfg := DefaultServerConfig()
	cfg.MaxInFlight = 1
	s := testServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(`{"prompt":"wait"}`)).WithContext(ctx))
		done <- w
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("upstream not started")
	}
	w := request(s, "POST", "/inference", `{"prompt":"overflow"}`)
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" || len(s.slots) != 1 {
		t.Fatal("gateway queued work above its limit")
	}
	if request(s, "GET", "/healthz", "").Code != 200 || request(s, "GET", "/readyz", "").Code != 200 {
		t.Fatal("admission saturation changed probe readiness")
	}
	cancel()
	select {
	case w := <-done:
		if w.Code != 504 {
			t.Fatalf("cancel: %d", w.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("client cancellation not propagated")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("upstream context not canceled")
	}
	if len(s.slots) != 0 {
		t.Fatal("canceled request leaked admission slot")
	}
}

func TestGatewayExpiredDiscoveryFailsClosed(t *testing.T) {
	d := mustDiscovery(t, listFunc(func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
		return &discoveryv1.EndpointSliceList{Items: []discoveryv1.EndpointSlice{*sliceFixture()}}, nil
	}))
	now := time.Now()
	d.now = func() time.Time { return now }
	refresh(t, d)
	s := testServer(t, d, DefaultServerConfig())
	if request(s, "GET", "/readyz", "").Code != 200 {
		t.Fatal("fresh discovery not ready")
	}
	now = now.Add(5 * time.Second)
	if request(s, "GET", "/readyz", "").Code != 503 || request(s, "POST", "/inference", `{"prompt":"hi"}`).Code != 503 {
		t.Fatal("stale discovery still routed")
	}
}

func TestGatewayIPv6Forwarding(t *testing.T) {
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	backend := httptest.NewUnstartedServer(mockinference.New("fake-v6"))
	backend.Listener = listener
	backend.Start()
	defer backend.Close()
	e := endpointFor(t, backend.URL)
	s := testServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), DefaultServerConfig())
	if w := request(s, "POST", "/inference", `{"prompt":"IPv6"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "fake-v6") {
		t.Fatalf("IPv6 forwarding: %d %s", w.Code, w.Body)
	}
}
