package inferenceload

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/gateway"
	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
	"k8s.io/apimachinery/pkg/types"
)

type endpointPool []gateway.Endpoint

func (p endpointPool) Endpoints() []gateway.Endpoint { return p }

// This is an application integration smoke check, not a comparative benchmark.
// Optional evidence output is explicit and must name a new directory per run.
func TestLoadThroughRealGatewayPolicies(t *testing.T) {
	var pool endpointPool
	for i := 0; i < 2; i++ {
		backend := httptest.NewServer(mockinference.New("fake-gpu-" + strconv.Itoa(i)))
		t.Cleanup(backend.Close)
		u, _ := url.Parse(backend.URL)
		host, port, err := net.SplitHostPort(u.Host)
		if err != nil {
			t.Fatal(err)
		}
		n, _ := strconv.Atoi(port)
		pool = append(pool, gateway.Endpoint{Namespace: "models", PodName: "pod-" + strconv.Itoa(i), PodUID: types.UID("uid-" + strconv.Itoa(i)), Address: host, Port: int32(n)})
	}
	var previous *Report
	for _, policy := range []string{"round_robin", "least_queue", "weighted"} {
		t.Run(policy, func(t *testing.T) {
			serverConfig := gateway.DefaultServerConfig()
			serverConfig.Policy = policy
			server, err := gateway.NewServer(pool, serverConfig)
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- server.Serve(ctx, listener) }()
			defer func() {
				cancel()
				if err := receive(t, done); err != nil {
					t.Error(err)
				}
			}()
			address := "http://" + listener.Addr().String()
			probe := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
			defer probe.CloseIdleConnections()
			ready, deadline := false, time.Now().Add(3*time.Second)
			for time.Now().Before(deadline) {
				response, err := probe.Get(address + "/readyz")
				if err == nil {
					_, _ = io.Copy(io.Discard, response.Body)
					response.Body.Close()
					ready = response.StatusCode == 200
				}
				if ready {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if !ready {
				t.Fatal("real gateway never became ready")
			}
			cfg := testConfig(t)
			cfg.URL, cfg.Policy, cfg.Scenario, cfg.Concurrency = address+"/inference", policy, "integration-smoke", 2
			cfg.BackendConfigFile = filepath.Join(t.TempDir(), "backend-settings.txt")
			if err := os.WriteFile(cfg.BackendConfigFile, []byte("local mock pool: replicas=2 concurrency=2 queueCapacity=16 baseDelayMs=10 workUnitDelayMs=1 maxWorkUnits=256\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if evidence := os.Getenv("INFERENCE_LOAD_TEST_EVIDENCE"); evidence != "" {
				cfg.OutputDir = filepath.Join(evidence, policy)
			}
			report, err := Run(context.Background(), cfg)
			if err != nil || report.Measured.Successful != 12 || !report.ValidForComparison || report.Measured.PolicyConfirmed != 12 {
				t.Fatalf("real policy forwarding/load artifacts: %+v %v", report, err)
			}
			for identity := range report.Measured.BackendCounts {
				if identity != pool[0].ID() && identity != pool[1].ID() {
					t.Fatalf("unknown selected pod %q", identity)
				}
			}
			if previous != nil {
				if err := ValidateComparable(*previous, report); err != nil {
					t.Fatal(err)
				}
			}
			previous = &report
		})
	}
}
