package mockinference

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSimulationEnvironment(t *testing.T) {
	cfg, err := ParseEnvironment(func(string) string { return "" })
	if err != nil || cfg.Simulation == nil || *cfg.Simulation != DefaultSimulation() {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	for name, bounds := range map[string][2]int{
		"SIM_CONCURRENCY": {1, 256}, "SIM_QUEUE_CAPACITY": {0, 4096},
		"SIM_BASE_DELAY_MS": {0, 1000}, "SIM_WORK_UNIT_DELAY_MS": {0, 20}, "SIM_MAX_WORK_UNITS": {1, 256},
	} {
		for _, value := range []string{fmt.Sprint(bounds[0]), fmt.Sprint(bounds[1])} {
			if _, err := ParseEnvironment(func(key string) string {
				if key == name {
					return value
				}
				return ""
			}); err != nil {
				t.Fatalf("%s=%s: %v", name, value, err)
			}
		}
		for _, value := range []string{fmt.Sprint(bounds[0] - 1), fmt.Sprint(bounds[1] + 1), "1.5", "bad"} {
			if _, err := ParseEnvironment(func(key string) string {
				if key == name {
					return value
				}
				return ""
			}); err == nil {
				t.Fatalf("accepted %s=%s", name, value)
			}
		}
	}
	settings := map[string]string{"PORT": "9090", "FAKE_GPU_DEVICES": "fake-gpu-7", "SIM_CONCURRENCY": "3", "SIM_QUEUE_CAPACITY": "0", "SIM_BASE_DELAY_MS": "0", "SIM_WORK_UNIT_DELAY_MS": "0", "SIM_MAX_WORK_UNITS": "2"}
	cfg, err = ParseEnvironment(func(key string) string { return settings[key] })
	if err != nil || cfg.Port != 9090 || cfg.Devices != "fake-gpu-7" || *cfg.Simulation != (SimulationConfig{Concurrency: 3, MaxWorkUnits: 2}) {
		t.Fatalf("explicit zero configuration lost: %+v %v", cfg, err)
	}
	if _, err := NewWithSimulation("", SimulationConfig{}); err == nil {
		t.Fatal("accepted zero concurrency")
	}
}

func TestRequestWorkAndSize(t *testing.T) {
	for _, tc := range []struct {
		prompt string
		units  int
	}{
		{"x", 1}, {strings.Repeat("x", 256), 1}, {strings.Repeat("x", 257), 2}, {strings.Repeat("界", 86), 2},
	} {
		body, _ := json.Marshal(Request{Prompt: tc.prompt})
		r, err := DecodeRequest(body)
		if err != nil || r.WorkUnits() != tc.units {
			t.Fatalf("cost %d: %+v %v", tc.units, r, err)
		}
	}
	s, err := NewWithSimulation("fake-gpu-1", SimulationConfig{Concurrency: 1, MaxWorkUnits: 1})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	body, _ := json.Marshal(Request{Prompt: strings.Repeat("x", 257)})
	s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(string(body))))
	if w.Code != 413 || s.Stats().RejectedRequests != 1 || s.Stats().ActiveRequests != 0 {
		t.Fatalf("oversize admitted: %d %+v", w.Code, s.Stats())
	}
	// Configured service time scales with UTF-8 byte cost; it is no real latency model.
	s, err = NewWithSimulation("", SimulationConfig{Concurrency: 1, MaxWorkUnits: 3, WorkUnitDelayMS: 20})
	if err != nil {
		t.Fatal(err)
	}
	body, _ = json.Marshal(Request{Prompt: strings.Repeat("x", 513)})
	start := time.Now()
	w = httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(string(body))))
	if w.Code != 200 || time.Since(start) < 60*time.Millisecond || s.Stats().MeanLatencyMS < 60 {
		t.Fatalf("service delay missing: %d %+v", w.Code, s.Stats())
	}
}

func waitStats(t *testing.T, s *Server, match func(Stats) bool) Stats {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		stats := s.Stats()
		if match(stats) {
			return stats
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("state transition timed out: %+v", s.Stats())
	return Stats{}
}

func asyncRequest(s *Server, prompt string) (context.CancelFunc, <-chan *httptest.ResponseRecorder) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *httptest.ResponseRecorder, 1)
	body, _ := json.Marshal(Request{Prompt: prompt})
	go func() {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(string(body))).WithContext(ctx))
		done <- w
	}()
	return cancel, done
}

func receive(t *testing.T, done <-chan *httptest.ResponseRecorder, want int) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case w := <-done:
		if w.Code != want {
			t.Fatalf("status %d want %d: %s", w.Code, want, w.Body)
		}
		return w
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not return")
	}
	return nil
}

func TestBoundedAdmissionAndCancellation(t *testing.T) {
	s, _ := NewWithSimulation("fake-gpu-0", SimulationConfig{Concurrency: 1, QueueCapacity: 1, BaseDelayMS: 1000, MaxWorkUnits: 4})
	cancelActive, active := asyncRequest(s, "x")
	defer cancelActive()
	waitStats(t, s, func(st Stats) bool { return st.ActiveRequests == 1 })
	cancelQueued, queued := asyncRequest(s, strings.Repeat("q", 257))
	defer cancelQueued()
	st := waitStats(t, s, func(st Stats) bool { return st.QueuedRequests == 1 })
	if st.ActiveWorkUnits != 1 || st.QueuedWorkUnits != 2 || st.SimulatedGPUBusyPercent != 100 {
		t.Fatalf("incoherent snapshot: %+v", st)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(`{"prompt":"overflow"}`)))
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("unbounded admission: %d %s", w.Code, w.Body)
	}
	ready := httptest.NewRecorder()
	s.ServeHTTP(ready, httptest.NewRequest("GET", "/readyz", nil))
	if ready.Code != 200 {
		t.Fatal("saturation must not change lifecycle readiness")
	}
	cancelQueued()
	receive(t, queued, 504)
	if st = s.Stats(); st.QueuedRequests != 0 || st.QueuedWorkUnits != 0 || st.CanceledRequests != 1 {
		t.Fatalf("queued cancellation leaked: %+v", st)
	}
	cancelNext, next := asyncRequest(s, strings.Repeat("n", 513))
	defer cancelNext()
	waitStats(t, s, func(st Stats) bool { return st.QueuedRequests == 1 })
	cancelActive()
	receive(t, active, 504)
	waitStats(t, s, func(st Stats) bool {
		return st.ActiveRequests == 1 && st.ActiveWorkUnits == 3 && st.QueuedRequests == 0
	})
	cancelNext()
	receive(t, next, 504)
	st = s.Stats()
	if st.ActiveRequests != 0 || st.ActiveWorkUnits != 0 || st.CanceledRequests != 3 || st.RejectedRequests != 1 {
		t.Fatalf("capacity leaked: %+v", st)
	}
}

func TestFIFOAndZeroQueue(t *testing.T) {
	s, _ := NewWithSimulation("", SimulationConfig{Concurrency: 1, QueueCapacity: 2, BaseDelayMS: 50, MaxWorkUnits: 1})
	cancelA, a := asyncRequest(s, "active")
	defer cancelA()
	waitStats(t, s, func(st Stats) bool { return st.ActiveRequests == 1 })
	cancelB, b := asyncRequest(s, "first")
	defer cancelB()
	waitStats(t, s, func(st Stats) bool { return st.QueuedRequests == 1 })
	cancelC, c := asyncRequest(s, "second")
	defer cancelC()
	waitStats(t, s, func(st Stats) bool { return st.QueuedRequests == 2 })
	receive(t, a, 200)
	select {
	case w := <-b:
		if w.Code != 200 {
			t.Fatalf("first waiter status: %d", w.Code)
		}
	case <-c:
		t.Fatal("second waiter completed before first")
	case <-time.After(3 * time.Second):
		t.Fatal("FIFO queue stalled")
	}
	// The second waiter cannot finish until the first has released the sole slot.
	if s.Stats().CompletedRequests < 2 {
		t.Fatal("first waiter did not finish")
	}
	receive(t, c, 200)
	if st := s.Stats(); st.CompletedRequests != 3 || st.ActiveRequests != 0 || st.QueuedRequests != 0 {
		t.Fatalf("FIFO drain: %+v", st)
	}
	s, _ = NewWithSimulation("", SimulationConfig{Concurrency: 1, BaseDelayMS: 1000, MaxWorkUnits: 1})
	cancelA, a = asyncRequest(s, "active")
	defer cancelA()
	waitStats(t, s, func(st Stats) bool { return st.ActiveRequests == 1 })
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(`{"prompt":"full"}`)))
	if w.Code != 429 || s.Stats().QueuedRequests != 0 {
		t.Fatal("zero waiting queue not honored")
	}
	cancelA()
	receive(t, a, 504)
}

func TestRacingPromotionCancellationAndShutdown(t *testing.T) {
	for i := 0; i < 30; i++ {
		s, _ := NewWithSimulation("", SimulationConfig{Concurrency: 1, QueueCapacity: 1, BaseDelayMS: 1000, MaxWorkUnits: 1})
		cancelA, a := asyncRequest(s, "active")
		waitStats(t, s, func(st Stats) bool { return st.ActiveRequests == 1 })
		cancelB, b := asyncRequest(s, "waiting")
		waitStats(t, s, func(st Stats) bool { return st.QueuedRequests == 1 })
		var wg sync.WaitGroup
		for _, f := range []func(){cancelA, cancelB, s.stopAdmission} {
			wg.Add(1)
			go func(f func()) { defer wg.Done(); f() }(f)
		}
		wg.Wait()
		receive(t, a, 504)
		select {
		case w := <-b:
			if w.Code != 503 && w.Code != 504 {
				t.Fatalf("shutdown/cancel status %d", w.Code)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("racing waiter leaked")
		}
		st := s.Stats()
		if st.Ready || st.ActiveRequests != 0 || st.QueuedRequests != 0 || st.ActiveWorkUnits != 0 || st.QueuedWorkUnits != 0 || st.CanceledRequests+st.RejectedRequests != 2 {
			t.Fatalf("race leaked capacity or counters: %+v", st)
		}
	}
}

func TestShutdownRejectsQueueAndDrainsActive(t *testing.T) {
	s, _ := NewWithSimulation("", SimulationConfig{Concurrency: 1, QueueCapacity: 1, BaseDelayMS: 100, MaxWorkUnits: 1})
	cancelA, a := asyncRequest(s, "active")
	defer cancelA()
	waitStats(t, s, func(st Stats) bool { return st.ActiveRequests == 1 })
	cancelB, b := asyncRequest(s, "waiting")
	defer cancelB()
	waitStats(t, s, func(st Stats) bool { return st.QueuedRequests == 1 })
	s.stopAdmission()
	receive(t, b, 503)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(`{"prompt":"late"}`)))
	if w.Code != 503 {
		t.Fatal("admitted after shutdown")
	}
	receive(t, a, 200)
	st := s.Stats()
	if st.Ready || st.ActiveRequests != 0 || st.QueuedRequests != 0 || st.RejectedRequests != 2 || st.CompletedRequests != 1 || st.CanceledRequests != 0 {
		t.Fatalf("shutdown state: %+v", st)
	}
}

func TestStatsUnderConcurrentLoad(t *testing.T) {
	s, _ := NewWithSimulation("fake-gpu-0", SimulationConfig{Concurrency: 3, QueueCapacity: 5, BaseDelayMS: 40, MaxWorkUnits: 4})
	var wg sync.WaitGroup
	statuses := make(chan int, 128)
	for i := 0; i < 128; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body, _ := json.Marshal(Request{Prompt: strings.Repeat("x", 1+256*(i%4))})
			w := httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest("POST", "/inference", strings.NewReader(string(body))))
			statuses <- w.Code
		}(i)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", "/stats", nil))
		var st Stats
		if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if st.ActiveRequests < 0 || st.ActiveRequests > 3 || st.QueuedRequests < 0 || st.QueuedRequests > 5 || st.ActiveWorkUnits < st.ActiveRequests || st.ActiveWorkUnits > 4*st.ActiveRequests || st.QueuedWorkUnits < st.QueuedRequests || st.QueuedWorkUnits > 4*st.QueuedRequests || st.SimulatedGPUBusyPercent != 100*float64(st.ActiveRequests)/3 || !st.Simulation {
			t.Fatalf("inconsistent snapshot: %+v", st)
		}
		select {
		case <-done:
			goto complete
		default:
			time.Sleep(time.Millisecond)
		}
	}
complete:
	close(statuses)
	counts := map[int]uint64{}
	for code := range statuses {
		counts[code]++
	}
	st := s.Stats()
	if counts[200] == 0 || counts[429] == 0 || counts[200]+counts[429] != 128 || st.CompletedRequests != counts[200] || st.RejectedRequests != counts[429] || st.ActiveRequests != 0 || st.QueuedRequests != 0 || st.MeanLatencyMS < 40 {
		t.Fatalf("load accounting: %v %+v", counts, st)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/stats", nil))
	if w.Code != 405 || w.Header().Get("Allow") != "GET" {
		t.Fatal("stats method contract")
	}
	w = httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/stats", nil))
	var wire Stats
	if err := json.Unmarshal(w.Body.Bytes(), &wire); err != nil || !reflect.DeepEqual(wire, st) {
		t.Fatalf("stats JSON mismatch: %+v %v", wire, err)
	}
}
