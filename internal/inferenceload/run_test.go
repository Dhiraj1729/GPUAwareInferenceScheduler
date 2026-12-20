package inferenceload

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

func success(w http.ResponseWriter, policy string) {
	w.Header().Set("X-Inference-Backend", testBackend)
	w.Header().Set("X-Routing-Policy", policy)
	_, _ = io.WriteString(w, `{"response":"mock result","devices":"fake-gpu"}`)
}

func rowsFor(t *testing.T, dir, name string) []map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) == 0 || !reflect.DeepEqual(rows[0], csvHeader) {
		t.Fatalf("invalid CSV: %v %v", rows, err)
	}
	var result []map[string]string
	for _, values := range rows[1:] {
		row := map[string]string{}
		for i, name := range rows[0] {
			row[name] = values[i]
		}
		result = append(result, row)
	}
	return result
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for load lifecycle")
		var zero T
		return zero
	}
}

func TestRunReproducibleWorkloadAndSeparateWarmup(t *testing.T) {
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		data, _ := io.ReadAll(r.Body)
		prompt, err := mockinference.DecodeRequest(data)
		if err != nil || len(data) > int(mockinference.MaxBodyBytes) || len(prompt.Prompt) == 0 || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("invalid generated request: %v bytes=%d", err, len(data))
		}
		success(w, "round_robin")
	}))
	defer backend.Close()
	cfg := testConfig(t)
	cfg.URL, cfg.Requests, cfg.Warmup, cfg.Seed = backend.URL+"/inference", 31, 5, 42
	cfg.PromptBytes = []int{1, 255, 256, 257, 4096, MaxPromptBytes}
	settings := []byte("simulation:\n  concurrency: 2\n  queueCapacity: 16\n")
	cfg.BackendConfigFile = filepath.Join(t.TempDir(), "backend.yaml")
	if err := os.WriteFile(cfg.BackendConfigFile, settings, 0600); err != nil {
		t.Fatal(err)
	}
	first, err := Run(context.Background(), cfg)
	if err != nil || !first.ValidForComparison || first.Measured.Attempted != 31 || first.Warmup.Attempted != 5 || first.Measured.Successful != 31 || calls.Load() != 36 {
		t.Fatalf("run: %+v %v", first, err)
	}
	if first.Settings.BackendConfig.Content != string(settings) || first.Measured.AllLatency.Count != 31 || first.Warmup.AllLatency.Count != 5 {
		t.Fatal("settings/warmup missing or measured latency contaminated")
	}
	for name, want := range first.ArtifactSHA256 {
		data, err := os.ReadFile(filepath.Join(cfg.OutputDir, name))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != want {
			t.Fatal("artifact hash mismatch")
		}
	}
	firstRows := rowsFor(t, cfg.OutputDir, "requests.csv")
	if len(rowsFor(t, cfg.OutputDir, "warmup.csv")) != 5 || len(firstRows) != 31 {
		t.Fatal("one-row-per-attempt or warmup separation failed")
	}
	plan := func(rows []map[string]string) map[string]string {
		result := map[string]string{}
		for _, row := range rows {
			if _, exists := result[row["request_id"]]; exists {
				t.Fatal("duplicate request ID")
			}
			result[row["request_id"]] = row["prompt_bytes"]
			bytes, _ := strconv.Atoi(row["prompt_bytes"])
			if row["work_units"] != strconv.Itoa((bytes+255)/256) || row["phase"] != "measured" || row["response_policy"] != cfg.Policy {
				t.Fatalf("incomplete CSV identity/units: %v", row)
			}
		}
		return result
	}
	cfg.OutputDir, cfg.Warmup, cfg.Concurrency = filepath.Join(t.TempDir(), "run"), 0, 1
	second, err := Run(context.Background(), cfg)
	if err != nil || !reflect.DeepEqual(plan(firstRows), plan(rowsFor(t, cfg.OutputDir, "requests.csv"))) || first.Measured.WorkloadSHA256 != second.Measured.WorkloadSHA256 {
		t.Fatalf("workload changed with scheduling/warmup: %v", err)
	}
	cfg.OutputDir, cfg.Seed = filepath.Join(t.TempDir(), "run"), 43
	third, err := Run(context.Background(), cfg)
	if err != nil || third.Measured.WorkloadSHA256 == first.Measured.WorkloadSHA256 {
		t.Fatalf("seed had no effect: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(cfg.OutputDir, "summary.json"))
	var persisted Report
	if err != nil || json.Unmarshal(data, &persisted) != nil || persisted.Measured.Attempted != 31 || persisted.Settings.Seed != 43 {
		t.Fatal("summary did not round trip")
	}
}

func TestFixedWorkersAndCanceledAttemptsAreRecorded(t *testing.T) {
	for _, cancelRun := range []bool{false, true} {
		t.Run(strconv.FormatBool(cancelRun), func(t *testing.T) {
			var calls, active, maximum atomic.Int32
			started, release := make(chan struct{}, 4), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				calls.Add(1)
				n := active.Add(1)
				defer active.Add(-1)
				for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
				}
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-release:
					success(w, "round_robin")
				case <-r.Context().Done():
				}
			}))
			defer func() { unblock(); backend.Close() }()
			cfg := testConfig(t)
			cfg.URL, cfg.Requests, cfg.Concurrency = backend.URL+"/inference", 100, 4
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			type outcome struct {
				report Report
				err    error
			}
			done := make(chan outcome, 1)
			go func() { r, err := Run(ctx, cfg); done <- outcome{r, err} }()
			for i := 0; i < 4; i++ {
				receive(t, started)
			}
			if cancelRun {
				cancel()
			} else {
				unblock()
			}
			got := receive(t, done)
			rows := rowsFor(t, cfg.OutputDir, "requests.csv")
			if maximum.Load() != 4 || got.report.Measured.Attempted != len(rows) {
				t.Fatalf("worker bound or missing CSV attempts: max=%d rows=%d %+v", maximum.Load(), len(rows), got.report.Measured)
			}
			if cancelRun {
				if !errors.Is(got.err, context.Canceled) || got.report.ValidForComparison || got.report.Measured.Complete || len(rows) < 4 || len(rows) > 8 || got.report.Measured.Unstarted != 100-len(rows) || calls.Load() != 4 {
					t.Fatalf("canceled attempts disappeared or unstarted attempts invented: %+v %v calls=%d", got.report, got.err, calls.Load())
				}
				for _, row := range rows {
					if row["http_status"] != "0" || row["error_kind"] != "canceled" || row["error"] == "" {
						t.Fatalf("cancellation omitted: %v", row)
					}
				}
			} else if got.err != nil || !got.report.ValidForComparison || calls.Load() != 100 || got.report.Measured.Successful != 100 {
				t.Fatalf("complete bounded run: %+v %v", got.report, got.err)
			}
		})
	}
}

func TestHTTPAndTransportFailuresRemainInMetrics(t *testing.T) {
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		n := calls.Add(1)
		if n != 2 && n != 4 {
			w.Header().Set("X-Inference-Backend", testBackend)
			w.Header().Set("X-Routing-Policy", "round_robin")
		}
		switch n {
		case 1:
			success(w, "round_robin")
		case 2:
			w.WriteHeader(429) // Legitimate pre-dispatch response without identities.
		case 3:
			w.WriteHeader(503)
		case 4:
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		case 5:
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			t.Error("POST retried")
		}
	}))
	defer backend.Close()
	cfg := testConfig(t)
	cfg.URL, cfg.Requests, cfg.Concurrency, cfg.Timeout = backend.URL+"/inference", 5, 1, 100*time.Millisecond
	report, err := Run(context.Background(), cfg)
	s := report.Measured
	if err != nil || !report.ValidForComparison || s.Attempted != 5 || s.Successful != 1 || s.Failed != 4 || s.AllLatency.Count != 5 || s.SuccessLatency.Count != 1 || s.ErrorRate != .8 || s.StatusCounts[0] != 1 || s.StatusCounts[200] != 2 || s.ErrorCounts["timeout"] != 1 || calls.Load() != 5 || s.Unassigned != 2 {
		t.Fatalf("lost failures or retried traffic: %+v %v calls=%d", report, err, calls.Load())
	}
	rows := rowsFor(t, cfg.OutputDir, "requests.csv")
	if rows[4]["http_status"] != "200" || rows[4]["error_kind"] != "timeout" {
		t.Fatal("response headers received before body timeout were lost")
	}
}

func TestResponseContractFailuresAndRedirectSafety(t *testing.T) {
	for _, mode := range []string{"wrong_policy", "duplicate_policy", "duplicate_backend", "missing_policy", "missing_backend", "invalid_backend", "invalid_json", "missing_devices", "oversized_body", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			var redirects atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirects.Add(1) }))
			defer target.Close()
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Inference-Backend", testBackend)
				w.Header().Set("X-Routing-Policy", "round_robin")
				switch mode {
				case "wrong_policy":
					w.Header().Set("X-Routing-Policy", "weighted")
				case "duplicate_policy":
					w.Header().Add("X-Routing-Policy", "weighted")
				case "duplicate_backend":
					w.Header().Add("X-Inference-Backend", testBackend)
				case "missing_policy":
					w.Header().Del("X-Routing-Policy")
				case "missing_backend":
					w.Header().Del("X-Inference-Backend")
				case "invalid_backend":
					w.Header().Set("X-Inference-Backend", "service-name")
				case "invalid_json":
					_, _ = io.WriteString(w, `{`)
					return
				case "missing_devices":
					_, _ = io.WriteString(w, `{"response":"ok"}`)
					return
				case "oversized_body":
					_, _ = io.WriteString(w, strings.Repeat("x", maxResponseBytes+1))
					return
				case "redirect":
					w.Header().Set("Location", target.URL)
					w.WriteHeader(307)
					return
				}
				_, _ = io.WriteString(w, `{"response":"ok","devices":"fake"}`)
			}))
			defer backend.Close()
			cfg := testConfig(t)
			cfg.URL, cfg.Requests = backend.URL+"/inference", 1
			report, err := Run(context.Background(), cfg)
			if mode == "redirect" {
				if err != nil || redirects.Load() != 0 || report.Measured.StatusCounts[307] != 1 || report.Measured.Successful != 0 {
					t.Fatalf("redirect followed: %+v %v", report, err)
				}
			} else if err == nil || report.ValidForComparison || report.Measured.ContractErrors != 1 || report.Measured.Successful != 0 {
				t.Fatalf("bad gateway response accepted: %+v %v", report, err)
			}
			if len(rowsFor(t, cfg.OutputDir, "requests.csv")) != 1 {
				t.Fatal("invalid response observation dropped")
			}
		})
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCSVWriteFailureStopsSchedulingAndJoinsWorkers(t *testing.T) {
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); success(w, "round_robin") }))
	defer backend.Close()
	cfg := testConfig(t)
	cfg.URL = backend.URL + "/inference"
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	s, err := runPhase(context.Background(), client, cfg, "measured", 1000, csv.NewWriter(brokenWriter{}))
	if !errors.Is(err, io.ErrClosedPipe) || s.Complete || s.Attempted >= 1000 || calls.Load() == 0 {
		t.Fatalf("CSV error hidden or failed to stop traffic: %+v %v calls=%d", s, err, calls.Load())
	}
}

func TestNoOverwriteOrSilentUnknownPolicy(t *testing.T) {
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer backend.Close()
	cfg := testConfig(t)
	cfg.URL, cfg.Requests = backend.URL+"/inference", 3
	if err := os.Mkdir(cfg.OutputDir, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(cfg.OutputDir, "requests.csv")
	if err := os.WriteFile(marker, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), cfg); err == nil || calls.Load() != 0 {
		t.Fatal("existing results overwritten or traffic sent")
	}
	data, _ := os.ReadFile(marker)
	if string(data) != "keep me" {
		t.Fatal("existing CSV changed")
	}
	cfg.OutputDir = filepath.Join(t.TempDir(), "run")
	report, err := Run(context.Background(), cfg)
	if err == nil || report.ValidForComparison || report.Measured.Attempted != 3 || report.Measured.PolicyConfirmed != 0 || report.Measured.Failed != 3 {
		t.Fatalf("silently labeled a run with no observed gateway policy: %+v %v", report, err)
	}
	for _, content := range []string{strings.Repeat("x", maxBackendConfig+1), string([]byte{0xff})} {
		file := filepath.Join(t.TempDir(), "settings")
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readBackendConfig(file); err == nil {
			t.Fatal("unbounded/invalid settings accepted")
		}
	}
}

func TestPacingTimestampsAndMeasuredAnchor(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { success(w, "round_robin") }))
	defer backend.Close()
	cfg := testConfig(t)
	cfg.URL = backend.URL + "/inference"
	cfg.Requests, cfg.Warmup, cfg.Rate = 4, 2, 50
	var anchor time.Time
	calls := 0
	cfg.MeasuredStart = func(at time.Time) { anchor = at; calls++ }
	report, err := Run(context.Background(), cfg)
	if err != nil || calls != 1 || !anchor.Equal(*report.Measured.StartedAt) || report.Measured.ElapsedMS < 59 || report.Settings.Rate != 50 {
		t.Fatalf("pacing/anchor: %+v %v", report, err)
	}
	for _, row := range rowsFor(t, cfg.OutputDir, "requests.csv") {
		start, e1 := time.Parse(time.RFC3339Nano, row["started_at"])
		end, e2 := time.Parse(time.RFC3339Nano, row["finished_at"])
		if e1 != nil || e2 != nil || start.Before(anchor) || end.Before(start) {
			t.Fatalf("invalid time observations: %v", row)
		}
	}
}

func TestCancellationInterruptsPacingWait(t *testing.T) {
	started := make(chan struct{}, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { success(w, "round_robin"); started <- struct{}{} }))
	defer backend.Close()
	cfg := testConfig(t)
	cfg.URL = backend.URL + "/inference"
	cfg.Requests, cfg.Rate = 5, .1
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := Run(ctx, cfg); done <- err }()
	receive(t, started)
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("pacing wait ignored cancellation: %v", err)
	}
	if rows := rowsFor(t, cfg.OutputDir, "requests.csv"); len(rows) != 1 {
		t.Fatal("pacing cancellation fabricated attempts")
	}
}
