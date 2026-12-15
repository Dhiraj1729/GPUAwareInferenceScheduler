package gateway

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestConfiguration(t *testing.T) {
	valid := Config{Port: 8080, Namespace: "models", BackendService: "mock"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*Config){
		func(c *Config) { c.Port = 0 }, func(c *Config) { c.Port = 65536 }, func(c *Config) { c.Namespace = "" }, func(c *Config) { c.Namespace = "bad/name" }, func(c *Config) { c.BackendService = "" }, func(c *Config) { c.BackendService = "bad/name" },
	} {
		c := valid
		edit(&c)
		if err := c.Validate(); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	for _, edit := range []func(*DiscoveryConfig){
		func(c *DiscoveryConfig) { c.RefreshInterval = 0 }, func(c *DiscoveryConfig) { c.MaxAge = c.RefreshInterval }, func(c *DiscoveryConfig) { c.ListTimeout = 0 }, func(c *DiscoveryConfig) { c.ListTimeout = c.MaxAge },
	} {
		c := DefaultDiscoveryConfig("models", "mock")
		edit(&c)
		if _, err := NewDiscovery(listFunc(nil), c); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	if _, err := NewDiscovery(nil, DefaultDiscoveryConfig("models", "mock")); err == nil {
		t.Fatal("accepted missing lister")
	}
	source := sourceFunc(func() []Endpoint { return nil })
	for _, cfg := range []ServerConfig{{}, {RequestTimeout: time.Second}, {RequestTimeout: time.Second, MaxInFlight: 129}, {RequestTimeout: 31 * time.Second, MaxInFlight: 1}} {
		if _, err := NewServer(source, cfg); err == nil {
			t.Fatalf("accepted %+v", cfg)
		}
	}
	if _, err := NewServer(nil, DefaultServerConfig()); err == nil {
		t.Fatal("accepted missing endpoint source")
	}
}

func TestLocalConfigurationRequiresExplicitContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test-kubeconfig")
	cfg := clientcmdapi.Config{
		Clusters:  map[string]*clientcmdapi.Cluster{"project": {Server: "https://127.0.0.1:6443"}, "foreign": {Server: "https://127.0.0.1:1"}},
		Contexts:  map[string]*clientcmdapi.Context{"gpu-aware-inference-scheduler": {Cluster: "project", AuthInfo: "test"}, "hsm": {Cluster: "foreign", AuthInfo: "test"}},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{"test": {}}, CurrentContext: "hsm",
	}
	if err := clientcmd.WriteToFile(cfg, path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", path)
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	if _, err := kubeConfig(""); err == nil || !strings.Contains(err.Error(), "explicit --context") {
		t.Fatalf("silently used host context: %v", err)
	}
	got, err := kubeConfig("gpu-aware-inference-scheduler")
	if err != nil || got.Host != "https://127.0.0.1:6443" {
		t.Fatalf("explicit context: %+v %v", got, err)
	}
	if _, err := kubeConfig("missing"); err == nil {
		t.Fatal("accepted missing context")
	}
}

func TestGatewayLifecycleDrainsActiveRequest(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseBackend := func() { releaseOnce.Do(func() { close(release) }) }
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-release
		_, _ = io.WriteString(w, `{"response":"done","devices":"fake"}`)
	}))
	defer func() { releaseBackend(); backend.Close() }()
	e := endpointFor(t, backend.URL)
	s := testServer(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }), DefaultServerConfig())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, listener) }()
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	address := "http://" + listener.Addr().String()
	response, err := client.Get(address + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal("gateway not ready")
	}
	result := make(chan int, 1)
	go func() {
		response, err := client.Post(address+"/inference", "application/json", strings.NewReader(`{"prompt":"drain"}`))
		if err != nil {
			result <- 0
			return
		}
		response.Body.Close()
		result <- response.StatusCode
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not reach backend")
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for !s.stopping.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !s.stopping.Load() || request(s, "GET", "/readyz", "").Code != 503 || request(s, "POST", "/inference", `{"prompt":"late"}`).Code != 503 {
		t.Fatal("shutdown did not reject new requests")
	}
	releaseBackend()
	select {
	case status := <-result:
		if status != 200 {
			t.Fatalf("active request not drained: %d", status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("drain timed out")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit")
	}
	if _, err := client.Get(address + "/healthz"); err == nil {
		t.Fatal("listener remains open")
	}
	if len(s.slots) != 0 {
		t.Fatal("shutdown leaked active admission")
	}
}
