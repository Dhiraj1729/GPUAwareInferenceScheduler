package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
	"k8s.io/apimachinery/pkg/types"
)

func TestRoundRobinConcurrentHTTPToRealMocks(t *testing.T) {
	var endpoints []Endpoint
	for i := 0; i < 3; i++ {
		sim := mockinference.DefaultSimulation()
		sim.Concurrency = 256
		sim.BaseDelayMS = 0
		sim.WorkUnitDelayMS = 0
		mock, err := mockinference.NewWithSimulation(fmt.Sprintf("fake-gpu-%d", i), sim)
		if err != nil {
			t.Fatal(err)
		}
		backend := httptest.NewServer(mock)
		defer backend.Close()
		e := endpointFor(t, backend.URL)
		e.PodName = fmt.Sprintf("pod-%d", i)
		e.PodUID = types.UID(fmt.Sprintf("uid-%d", i))
		endpoints = append(endpoints, e)
	}
	s, err := NewServer(sourceFunc(func() []Endpoint { return endpoints }), DefaultServerConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.router.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(s)
	defer front.Close()
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	var counts [3]atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 72; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response, err := client.Post(front.URL+"/inference", "application/json", strings.NewReader(`{"prompt":"round robin"}`))
			if err != nil {
				t.Error(err)
				return
			}
			defer response.Body.Close()
			var result map[string]string
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Error(err)
				return
			}
			if response.StatusCode != 200 || response.Header.Get("X-Routing-Policy") != RoundRobin || result["response"] != "mock: round robin" {
				t.Errorf("unexpected response %d %+v", response.StatusCode, result)
				return
			}
			for i, e := range endpoints {
				if response.Header.Get("X-Inference-Backend") == e.ID() {
					counts[i].Add(1)
					if result["devices"] != fmt.Sprintf("fake-gpu-%d", i) {
						t.Error("selected header disagrees with backend response")
					}
					return
				}
			}
			t.Error("unknown selected backend")
		}()
	}
	wg.Wait()
	for i := range counts {
		if counts[i].Load() != 24 {
			t.Fatalf("unequal concurrent RR distribution: backend %d got %d", i, counts[i].Load())
		}
	}
}

func TestGatewayStatsEligibilityAndPolicyHeader(t *testing.T) {
	mock := mockinference.New("fake-gpu")
	backend := httptest.NewServer(mock)
	defer backend.Close()
	e := endpointFor(t, backend.URL)
	s, err := NewServer(sourceFunc(func() []Endpoint { return []Endpoint{e} }), DefaultServerConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if w := request(s, "POST", "/inference", `{"prompt":"before stats"}`); w.Code != 503 {
		t.Fatal("discovery without stats admitted work")
	}
	if err := s.router.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	w := request(s, "POST", "/inference", `{"prompt":"after stats"}`)
	if w.Code != 200 || w.Header().Get("X-Routing-Policy") != RoundRobin {
		t.Fatalf("RR response: %d %s", w.Code, w.Body)
	}
	// A valid fresh unready observation immediately excludes the endpoint.
	s.router.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) {
		stats := healthyStats(2, 16)
		stats.Ready = false
		return stats, nil
	}
	refreshRouter(t, s.router)
	if request(s, "GET", "/readyz", "").Code != 503 || request(s, "POST", "/inference", `{"prompt":"unready"}`).Code != 503 {
		t.Fatal("unready stats routed")
	}
}
