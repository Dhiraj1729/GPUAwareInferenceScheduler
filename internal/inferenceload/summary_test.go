package inferenceload

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testBackend = "models/pod-a/uid-a@127.0.0.1:8080"

func testConfig(t *testing.T) Config {
	t.Helper()
	cfg := DefaultConfig()
	cfg.OutputDir = filepath.Join(t.TempDir(), "run")
	cfg.Environment, cfg.Requests, cfg.Concurrency, cfg.WarmupPause = "local", 12, 3, 0
	return cfg
}

func TestConfigRejectsInvalidRuns(t *testing.T) {
	for _, edit := range []func(*Config){
		func(c *Config) { c.URL = "http://user:secret@localhost/inference" },
		func(c *Config) { c.URL = "http://localhost/inference?secret=value" },
		func(c *Config) { c.URL = "http://localhost/inference#fragment" },
		func(c *Config) { c.URL = "ftp://localhost/inference" },
		func(c *Config) { c.URL = "http://localhost/stats" },
		func(c *Config) { c.URL = "http://" },
		func(c *Config) { c.Requests = 0 }, func(c *Config) { c.Requests = MaxRequests + 1 },
		func(c *Config) { c.Concurrency = 0 }, func(c *Config) { c.Concurrency = MaxConcurrency + 1 },
		func(c *Config) { c.Warmup = -1 }, func(c *Config) { c.Warmup = 100001 },
		func(c *Config) { c.Timeout = 0 }, func(c *Config) { c.Timeout = time.Minute + 1 },
		func(c *Config) { c.Rate = math.NaN() }, func(c *Config) { c.Rate = math.Inf(1) }, func(c *Config) { c.Rate = -1 }, func(c *Config) { c.Rate = .01 }, func(c *Config) { c.Rate = 10001 },
		func(c *Config) { c.WarmupPause = -1 }, func(c *Config) { c.WarmupPause = 31 * time.Second },
		func(c *Config) { c.Policy = "unknown" }, func(c *Config) { c.Scenario = "two labels" },
		func(c *Config) { c.Environment = "gpu" }, func(c *Config) { c.OutputDir = "" },
		func(c *Config) { c.PromptBytes = nil }, func(c *Config) { c.PromptBytes = []int{0} },
		func(c *Config) { c.PromptBytes = []int{MaxPromptBytes + 1} },
		func(c *Config) { c.PromptBytes = make([]int, 129) },
	} {
		cfg := testConfig(t)
		edit(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Fatalf("accepted %+v", cfg)
		}
	}
	cfg := testConfig(t)
	cfg.PromptBytes = []int{1, MaxPromptBytes}
	cfg.URL = "http://127.0.0.1:8001/api/v1/namespaces/test/services/gateway:8080/proxy/inference"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSummaryIncludesFailuresAndUsesWallTime(t *testing.T) {
	a := newAccumulator(4)
	for i, latency := range []float64{1, 2, 30, 100} {
		row := observation{ID: i + 1, LatencyMS: latency, Status: 200, Backend: testBackend, Policy: "round_robin"}
		if i == 2 {
			row.Status, row.Error, row.ErrorKind = 429, "full", "http"
		}
		if i == 3 {
			row.Status, row.Backend, row.Policy, row.Error, row.ErrorKind = 0, "", "", "deadline", "timeout"
		}
		a.add(row, "round_robin")
	}
	s := a.finish(2*time.Second, true)
	if s.Attempted != 4 || s.Successful != 2 || s.Failed != 2 || s.ErrorRate != .5 || s.AttemptsPerSecond != 2 || s.SuccessfulPerSecond != 1 || s.StatusCounts[0] != 1 || s.StatusCounts[429] != 1 || s.BackendCounts[testBackend] != 3 {
		t.Fatalf("incorrect totals/rates: %+v", s)
	}
	if *s.AllLatency != (Latencies{Count: 4, P50MS: 2, P95MS: 100}) || *s.SuccessLatency != (Latencies{Count: 2, P50MS: 1, P95MS: 2}) {
		t.Fatalf("failure latency dropped or wrong quantiles: %+v %+v", s.AllLatency, s.SuccessLatency)
	}
	values := []float64{}
	for i := 20; i > 0; i-- {
		values = append(values, float64(i))
	}
	if got := latencySummary(values); *got != (Latencies{Count: 20, P50MS: 10, P95MS: 19}) {
		t.Fatalf("nearest-rank quantiles: %+v", got)
	}
	empty := newAccumulator(4).finish(0, false)
	if empty.AllLatency != nil || empty.SuccessLatency != nil || empty.Unstarted != 4 || math.IsNaN(empty.AttemptsPerSecond) {
		t.Fatalf("empty results invented latencies: %+v", empty)
	}
	if _, err := json.Marshal(empty); err != nil {
		t.Fatal(err)
	}
}

func TestCSVRoundTripPreservesErrorsAndIdentity(t *testing.T) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	cfg := testConfig(t)
	row := observation{ID: 7, Status: 504, Backend: testBackend, Policy: cfg.Policy, PromptBytes: 257, WorkUnits: 2,
		LatencyMS: 123.456789, Error: "timeout, \"quoted\"\nsecond line", ErrorKind: "timeout"}
	if err := w.Write(csvHeader); err != nil {
		t.Fatal(err)
	}
	if err := writeRow(w, cfg, "measured", row); err != nil {
		t.Fatal(err)
	}
	w.Flush()
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil || len(rows) != 2 || len(rows[1]) != len(csvHeader) || rows[1][6] != row.Error || rows[1][3] != testBackend || rows[1][4] != "123.456789" || rows[1][9] != "2" || rows[1][10] != "measured" {
		t.Fatalf("CSV lost observation: %v %v", rows, err)
	}
}

func TestComparisonRejectsMismatchedSettingsAndUnverifiedRuns(t *testing.T) {
	base := Report{SchemaVersion: 1, ValidForComparison: true,
		Settings: Settings{Policy: "round_robin", Scenario: "balanced", Environment: "local", Requests: 20,
			Concurrency: 4, Timeout: "1s", Seed: 42, Generator: GeneratorVersion, PromptBytes: []int{1, 257}, BackendConfig: &BackendConfig{SHA256: "same"}},
		Measured: PhaseSummary{WorkloadSHA256: "same-workload"}}
	other := base
	other.Settings.Policy = "weighted"
	if err := ValidateComparable(base, other); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*Report){
		func(r *Report) { r.ValidForComparison = false }, func(r *Report) { r.SchemaVersion = 0 },
		func(r *Report) { r.Settings.Environment = "unspecified" }, func(r *Report) { r.Settings.Environment = "kubernetes" },
		func(r *Report) { r.Settings.BackendConfig = nil },
		func(r *Report) { r.Settings.BackendConfig = &BackendConfig{SHA256: "different"} },
		func(r *Report) { r.Settings.Requests++ }, func(r *Report) { r.Settings.Concurrency++ },
		func(r *Report) { r.Settings.Rate = 10 },
		func(r *Report) { r.Settings.Seed++ }, func(r *Report) { r.Settings.PromptBytes = []int{1} },
		func(r *Report) { r.Settings.Timeout = "2s" }, func(r *Report) { r.Settings.Warmup++ },
		func(r *Report) { r.Settings.WarmupPause = "3s" }, func(r *Report) { r.Settings.Generator = "unknown" },
		func(r *Report) { r.Settings.Scenario = "different" }, func(r *Report) { r.Measured.WorkloadSHA256 = "different" },
		func(r *Report) { r.Warmup.WorkloadSHA256 = "different" },
	} {
		changed := other
		edit(&changed)
		if err := ValidateComparable(base, changed); err == nil {
			t.Fatalf("accepted mismatch: %+v", changed)
		}
	}
}

func TestBackendIdentityValidationAndBoundedCounts(t *testing.T) {
	for _, identity := range []string{testBackend, "models/pod/uid@[::1]:8080"} {
		if !validBackend(identity) {
			t.Fatalf("valid pod identity rejected: %s", identity)
		}
	}
	for _, identity := range []string{"", "some-service", "models/pod/@127.0.0.1:8080", "models/pod/uid@localhost:8080", "models/pod/uid@127.0.0.1:0", "=formula/pod/uid@127.0.0.1:80", strings.Repeat("x", 1025)} {
		if validBackend(identity) {
			t.Fatalf("invalid identity accepted: %s", identity)
		}
	}
	a := newAccumulator(MaxBackendIDs + 2)
	for i := 0; i < MaxBackendIDs+2; i++ {
		a.add(observation{Status: 200, Backend: "models/pod/uid-" + strconv.Itoa(i) + "@127.0.0.1:80"}, "round_robin")
	}
	if len(a.summary.BackendCounts) != MaxBackendIDs || a.summary.BackendOverflow != 2 {
		t.Fatal("backend identity cardinality was unbounded or silently discarded")
	}
}
