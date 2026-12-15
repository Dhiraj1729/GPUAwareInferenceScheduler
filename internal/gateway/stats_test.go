package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

func TestStatsHTTPContractAndValidation(t *testing.T) {
	good := healthyStats(2, 16)
	encode := func(value any) string {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	edit := func(fn func(*mockinference.Stats)) string { s := good; fn(&s); return encode(s) }
	fields := map[string]any{}
	if err := json.Unmarshal([]byte(encode(good)), &fields); err != nil {
		t.Fatal(err)
	}
	missing := func(key string, null bool) string {
		copy := map[string]any{}
		for k, v := range fields {
			copy[k] = v
		}
		if null {
			copy[key] = nil
		} else {
			delete(copy, key)
		}
		return encode(copy)
	}
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"valid", encode(good), true},
		{"unready", edit(func(s *mockinference.Stats) { s.Ready = false }), true},
		{"unknown-additive-field", strings.TrimSuffix(encode(good), "}") + `,"future_field":42}`, true},
		{"malformed", `{`, false}, {"null", `null`, false}, {"array", `[]`, false},
		{"multiple-values", encode(good) + `{}`, false},
		{"missing-active", missing("active_requests", false), false}, {"null-active", missing("active_requests", true), false},
		{"missing-ready", missing("ready", false), false}, {"null-work", missing("queued_work_units", true), false},
		{"zero-capacity", edit(func(s *mockinference.Stats) { s.Capacity = 0 }), false},
		{"large-capacity", edit(func(s *mockinference.Stats) { s.Capacity = 257 }), false},
		{"large-queue", edit(func(s *mockinference.Stats) { s.QueueCapacity = 4097 }), false},
		{"negative-active", edit(func(s *mockinference.Stats) { s.ActiveRequests = -1 }), false},
		{"active-exceeds-capacity", edit(func(s *mockinference.Stats) { s.ActiveRequests = 3 }), false},
		{"queued-exceeds-capacity", edit(func(s *mockinference.Stats) { s.QueuedRequests = 17 }), false},
		{"missing-active-work", edit(func(s *mockinference.Stats) { s.ActiveRequests = 1; s.SimulatedGPUBusyPercent = 50 }), false},
		{"impossible-active-work", edit(func(s *mockinference.Stats) {
			s.ActiveRequests = 1
			s.ActiveWorkUnits = 257
			s.SimulatedGPUBusyPercent = 50
		}), false},
		{"orphan-queued-work", edit(func(s *mockinference.Stats) { s.QueuedWorkUnits = 1 }), false},
		{"zero-max-work", edit(func(s *mockinference.Stats) { s.MaxWorkUnits = 0 }), false},
		{"wrong-occupancy", edit(func(s *mockinference.Stats) { s.SimulatedGPUBusyPercent = 50 }), false},
		{"negative-latency", edit(func(s *mockinference.Stats) { s.MeanLatencyMS = -1 }), false},
		{"not-simulated", edit(func(s *mockinference.Stats) { s.Simulation = false }), false},
		{"too-large", strings.Repeat(" ", int(maxStatsBytes)) + encode(good), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.URL.Path != "/stats" || r.Header.Get("Authorization") != "" {
					t.Errorf("stats request: %s %s", r.Method, r.URL)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer backend.Close()
			e := endpointFor(t, backend.URL)
			r := testRouter(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }))
			_, err := r.getStats(context.Background(), e)
			if (err == nil) != tc.valid || calls.Load() != 1 {
				t.Fatalf("valid=%v err=%v calls=%d", tc.valid, err, calls.Load())
			}
		})
	}
}

func TestStatsHTTPFailuresAndTimeout(t *testing.T) {
	for _, status := range []int{429, 503, 307} {
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://127.0.0.1:1/must-not-follow")
			w.WriteHeader(status)
		}))
		e := endpointFor(t, backend.URL)
		r := testRouter(t, sourceFunc(func() []Endpoint { return []Endpoint{e} }))
		if _, err := r.getStats(context.Background(), e); err == nil {
			t.Fatalf("accepted stats status %d", status)
		}
		backend.Close()
	}
	stopped := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(stopped)
	}))
	defer backend.Close()
	e := endpointFor(t, backend.URL)
	cfg := DefaultRoutingConfig()
	cfg.StatsTimeout = 30 * time.Millisecond
	r, err := NewRouter(sourceFunc(func() []Endpoint { return []Endpoint{e} }), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.getStats(context.Background(), e); err == nil {
		t.Fatal("accepted timed-out stats body")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stats request not canceled")
	}
}

func TestStatsAgeBeginsBeforeGET(t *testing.T) {
	endpoints := routingEndpoints(1)
	r := testRouter(t, sourceFunc(func() []Endpoint { return endpoints }))
	now := time.Now()
	r.now = func() time.Time { return now }
	r.fetchStats = func(context.Context, Endpoint) (mockinference.Stats, error) {
		now = now.Add(time.Second)
		return healthyStats(2, 16), nil
	}
	refreshRouter(t, r)
	if r.Ready() {
		t.Fatal("slow sample gained a new freshness window at response completion")
	}
}
