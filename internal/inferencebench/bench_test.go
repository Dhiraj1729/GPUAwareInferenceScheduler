package inferencebench

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/inferenceload"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	c := DefaultConfig()
	c.OutputDir = filepath.Join(t.TempDir(), "suite")
	return c
}

func TestPlanBalancesPolicyOrderAndRejectsInvalidSuites(t *testing.T) {
	c := testConfig(t)
	p := plan(c)
	if len(p) != 36 {
		t.Fatal(len(p))
	}
	positions := map[string]map[int]int{}
	for _, r := range p {
		key := r.Scenario + "/" + r.Policy
		if positions[key] == nil {
			positions[key] = map[int]int{}
		}
		positions[key][(r.Sequence-1)%3]++
	}
	for key, counts := range positions {
		if len(counts) != 3 {
			t.Fatalf("policy order not balanced: %s %v", key, counts)
		}
	}
	for _, edit := range []func(*Config){func(c *Config) { c.OutputDir = "" }, func(c *Config) { c.Repetitions = 2 }, func(c *Config) { c.Repetitions = 11 }, func(c *Config) { c.Requests = 150 }, func(c *Config) { c.Requests = 100001 }, func(c *Config) { c.Scenarios = []string{"unknown"} }, func(c *Config) { c.Scenarios = []string{"balanced", "balanced"} }, func(c *Config) { c.Scenarios = nil }, func(c *Config) { c.CaseTimeout = time.Second }} {
		bad := c
		edit(&bad)
		if err := bad.Validate(); err == nil {
			t.Fatalf("invalid config accepted: %+v", bad)
		}
	}
}

func TestStatisticsAndAggregationPreserveDispersion(t *testing.T) {
	s := stats([]float64{30, 10, 20})
	if s.N != 3 || s.Mean != 20 || s.Median != 20 || s.Min != 10 || s.Max != 30 || s.SampleSD != 10 {
		t.Fatalf("stats=%+v", s)
	}
	if stats([]float64{1, 3}).Median != 2 || stats([]float64{1}).SampleSD != 0 || optionalStats(nil) != nil {
		t.Fatal("empty/even/single statistics")
	}
	var runs []RunResult
	for i := 1; i <= 3; i++ {
		runs = append(runs, RunResult{PlannedRun: PlannedRun{Scenario: "balanced", Policy: "weighted"}, Measured: inferenceload.PhaseSummary{Complete: true, SuccessfulPerSecond: float64(i) * 10, AllLatency: &inferenceload.Latencies{Count: 10, P50MS: float64(i), P95MS: float64(i) * 2}}, Analysis: Analysis{BackendAssignments: map[string]int{"backend-a": i}}})
	}
	runs = append(runs, RunResult{PlannedRun: PlannedRun{Scenario: "balanced", Policy: "weighted"}, Error: "invalid", Measured: inferenceload.PhaseSummary{Complete: true, SuccessfulPerSecond: 999}})
	c := aggregate(runs)
	if len(c) != 1 || c[0].Runs != 3 || c[0].SuccessfulPerSecond.Mean != 20 || c[0].AllP95.Median != 4 || c[0].SuccessP95 != nil || c[0].BackendAssignments["backend-a"].Mean != 2 {
		t.Fatalf("aggregate=%+v", c)
	}
}

func TestSuiteResetsFixturesRetainsArtifactsAndValidatesComparisons(t *testing.T) {
	c := testConfig(t)
	c.Requests = 3
	c.Scenarios = []string{"balanced"}
	c.CaseTimeout = 10 * time.Second
	r, err := Run(context.Background(), c, nil)
	if err != nil || !r.Complete || len(r.Runs) != 9 || len(r.Comparisons) != 3 {
		t.Fatalf("suite %+v err=%v", r, err)
	}
	ids := map[string]bool{}
	for _, run := range r.Runs {
		if run.Measured.Attempted != 3 || run.Measured.Successful != 3 || run.Error != "" {
			t.Fatalf("run=%+v", run)
		}
		data, err := os.ReadFile(filepath.Join(c.OutputDir, run.Directory, "endpoints.json"))
		if err != nil {
			t.Fatal(err)
		}
		var roles map[string]string
		if err = json.Unmarshal(data, &roles); err != nil {
			t.Fatal(err)
		}
		for id := range roles {
			ids[id] = true
		}
		for _, name := range []string{"requests.csv", "warmup.csv", "summary.json", "events.json"} {
			if _, err := os.Stat(filepath.Join(c.OutputDir, run.Directory, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(ids) < 4 {
		t.Fatal("fixtures were reused across repetitions")
	}
	data, err := os.ReadFile(filepath.Join(c.OutputDir, "comparison.md"))
	if err != nil || !strings.Contains(string(data), "sample SD") {
		t.Fatal("missing report/dispersion")
	}
	if _, err = Run(context.Background(), c, nil); err == nil {
		t.Fatal("suite overwrote existing evidence")
	}
	var load inferenceload.Report
	run := r.Runs[0]
	dir := filepath.Join(c.OutputDir, run.Directory)
	data, err = os.ReadFile(filepath.Join(dir, "summary.json"))
	if err != nil || json.Unmarshal(data, &load) != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(dir, "endpoints.json"))
	var roles map[string]string
	if err != nil || json.Unmarshal(data, &roles) != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "requests.csv")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("tampered\n")
	_ = f.Close()
	if _, err = analyze(load, roles, nil, false); err == nil {
		t.Fatal("tampered raw CSV was accepted")
	}
}

func TestFailureScheduleRecordsRealDisconnectionAndRecovery(t *testing.T) {
	c := testConfig(t)
	c.Requests = 180
	c.CaseTimeout = 10 * time.Second
	s, _ := scenario("failure")
	s.Warmup, s.WarmupPauseMS, s.Rate = 0, 0, 200
	s.Failure = &FailurePlan{DownMS: 60, RemoveMS: 100, ReplaceMS: 300}
	for i := range s.Backends {
		s.Backends[i].Simulation.BaseDelayMS = 5
		s.Backends[i].Simulation.WorkUnitDelayMS = 1
	}
	if err := os.MkdirAll(filepath.Join(c.OutputDir, "scenarios"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(c.OutputDir, "scenarios", "failure.json"), snapshot(s)); err != nil {
		t.Fatal(err)
	}
	r, load, err := runCase(context.Background(), c, s, PlannedRun{Sequence: 1, Scenario: "failure", Policy: "weighted", Repetition: 1})
	if err != nil || !load.ValidForComparison || r.Analysis.RecoveryMS == nil || r.Analysis.HealthyOutageSuccesses == 0 || r.Analysis.BackendSuccesses["backend-b-replacement"] == 0 || math.IsNaN(*r.Analysis.RecoveryMS) {
		t.Fatalf("failure result=%+v err=%v", r, err)
	}
	data, err := os.ReadFile(filepath.Join(c.OutputDir, r.Directory, "events.json"))
	var events []Event
	if err != nil || json.Unmarshal(data, &events) != nil || len(events) != 3 || events[0].ActualMS < 50 || events[2].ActualMS < 290 {
		t.Fatalf("events=%s err=%v", data, err)
	}
}

func TestInterruptedSuiteRetainsPartialManifest(t *testing.T) {
	c := testConfig(t)
	c.Requests = 3
	c.Scenarios = []string{"balanced"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Run(ctx, c, nil)
	if !errors.Is(err, context.Canceled) || r.Complete || len(r.Runs) != 0 {
		t.Fatalf("interrupted=%+v %v", r, err)
	}
	data, e := os.ReadFile(filepath.Join(c.OutputDir, "comparison.json"))
	if e != nil || !strings.Contains(string(data), "context canceled") {
		t.Fatal("lost partial manifest")
	}
}
