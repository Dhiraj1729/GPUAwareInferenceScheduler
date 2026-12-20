package inferencebench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/gateway"
	"github.com/Dhiraj1729/GpuNodeSelector/internal/inferenceload"
)

type RunResult struct {
	PlannedRun
	Directory string                     `json:"directory"`
	Error     string                     `json:"error,omitempty"`
	Measured  inferenceload.PhaseSummary `json:"measured"`
	Analysis  Analysis                   `json:"analysis"`
}

type SuiteReport struct {
	SchemaVersion      int          `json:"schema_version"`
	Environment        string       `json:"environment"`
	Config             Config       `json:"config"`
	CaseTimeout        string       `json:"case_timeout"`
	GoVersion          string       `json:"go_version"`
	OS                 string       `json:"os"`
	Architecture       string       `json:"architecture"`
	CPUs               int          `json:"logical_cpus"`
	GoMaxProcs         int          `json:"gomaxprocs"`
	WeightedRandomness string       `json:"weighted_randomness"`
	StartedAt          time.Time    `json:"started_at"`
	FinishedAt         time.Time    `json:"finished_at"`
	Complete           bool         `json:"complete"`
	Error              string       `json:"error,omitempty"`
	Plan               []PlannedRun `json:"plan"`
	Runs               []RunResult  `json:"runs"`
	Comparisons        []Comparison `json:"comparisons"`
}

func writeJSON(path string, value any) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	e := json.NewEncoder(f)
	e.SetIndent("", "  ")
	err = e.Encode(value)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func snapshot(s Scenario) any {
	sc, rc := gateway.DefaultServerConfig(), gateway.DefaultRoutingConfig()
	return struct {
		Schema   int            `json:"schema"`
		Harness  string         `json:"harness"`
		Scenario Scenario       `json:"scenario"`
		Gateway  map[string]any `json:"gateway_common_settings"`
	}{1, "loopback HTTP, actual Go gateway/mock; controlled endpoint membership (no Kubernetes)", s, map[string]any{
		"max_in_flight": sc.MaxInFlight, "request_timeout": sc.RequestTimeout.String(), "stats_interval": rc.RefreshInterval.String(),
		"stats_timeout": rc.StatsTimeout.String(), "stats_max_age": rc.MaxAge.String(), "stats_workers": rc.Workers,
	}}
}

func Run(ctx context.Context, cfg Config, progress io.Writer) (report SuiteReport, runErr error) {
	if err := cfg.Validate(); err != nil {
		return report, err
	}
	if progress == nil {
		progress = io.Discard
	}
	dir, err := filepath.Abs(cfg.OutputDir)
	if err != nil {
		return report, err
	}
	cfg.OutputDir = dir
	if err = os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return report, err
	}
	if err = os.Mkdir(dir, 0755); err != nil {
		return report, fmt.Errorf("benchmark output must be new: %w", err)
	}
	report = SuiteReport{SchemaVersion: 1, Environment: "local CPU-only loopback simulation", Config: cfg, CaseTimeout: cfg.CaseTimeout.String(), GoVersion: runtime.Version(), OS: runtime.GOOS, Architecture: runtime.GOARCH, CPUs: runtime.NumCPU(), GoMaxProcs: runtime.GOMAXPROCS(0), WeightedRandomness: "gateway startup RNG is unseeded by the harness; workload seed is fixed; repetitions retain this variation", StartedAt: time.Now().UTC(), Plan: plan(cfg)}
	defer func() {
		report.FinishedAt = time.Now().UTC()
		report.Complete = runErr == nil && len(report.Runs) == len(report.Plan)
		if runErr != nil {
			report.Error = runErr.Error()
		}
		report.Comparisons = aggregate(report.Runs)
		if err := writeJSON(filepath.Join(dir, "comparison.json"), report); err != nil {
			runErr = errors.Join(runErr, err)
			report.Complete = false
		}
		if err := writeMarkdown(filepath.Join(dir, "comparison.md"), report); err != nil {
			runErr = errors.Join(runErr, err)
			report.Complete = false
		}
	}()
	if err := writeJSON(filepath.Join(dir, "plan.json"), report); err != nil {
		return report, err
	}
	if err := os.Mkdir(filepath.Join(dir, "scenarios"), 0755); err != nil {
		return report, err
	}
	for _, name := range cfg.Scenarios {
		s, _ := scenario(name)
		if err := writeJSON(filepath.Join(dir, "scenarios", name+".json"), snapshot(s)); err != nil {
			return report, err
		}
	}
	baselines := map[string]inferenceload.Report{}
	for _, entry := range report.Plan {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		fmt.Fprintf(progress, "[%d/%d] %s repetition=%d policy=%s\n", entry.Sequence, len(report.Plan), entry.Scenario, entry.Repetition, entry.Policy)
		s, _ := scenario(entry.Scenario)
		result, load, err := runCase(ctx, cfg, s, entry)
		if err == nil {
			if base, ok := baselines[s.Name]; ok {
				err = inferenceload.ValidateComparable(base, load)
			} else {
				baselines[s.Name] = load
			}
		}
		if err != nil {
			result.Error = err.Error()
		}
		report.Runs = append(report.Runs, result)
		if err != nil {
			return report, fmt.Errorf("run %d %s/%s: %w", entry.Sequence, entry.Scenario, entry.Policy, err)
		}
	}
	return report, nil
}

func runCase(ctx context.Context, cfg Config, s Scenario, entry PlannedRun) (result RunResult, load inferenceload.Report, err error) {
	result = RunResult{PlannedRun: entry, Directory: filepath.Join("runs", fmt.Sprintf("%03d-%s-r%d-%s", entry.Sequence, s.Name, entry.Repetition, entry.Policy))}
	ctx, cancel := context.WithTimeout(ctx, cfg.CaseTimeout)
	defer cancel()
	f, err := startFixture(ctx, s, entry.Policy)
	if err != nil {
		return result, load, err
	}
	defer func() { err = errors.Join(err, f.close()) }()
	eventCtx, stopEvents := context.WithCancel(ctx)
	anchor := make(chan time.Time, 1)
	eventDone := make(chan error, 1)
	go func() {
		select {
		case start := <-anchor:
			eventDone <- f.failures(eventCtx, s, start)
		case <-eventCtx.Done():
			eventDone <- eventCtx.Err()
		}
	}()
	loadCfg := inferenceload.DefaultConfig()
	loadCfg.URL, loadCfg.Policy, loadCfg.Scenario, loadCfg.Environment = f.address+"/inference", entry.Policy, s.Name, "local"
	loadCfg.Requests, loadCfg.Concurrency, loadCfg.Rate, loadCfg.Seed = cfg.Requests, s.Concurrency, s.Rate, cfg.Seed
	loadCfg.Warmup, loadCfg.WarmupPause = s.Warmup, time.Duration(s.WarmupPauseMS)*time.Millisecond
	loadCfg.Timeout = 3 * time.Second
	loadCfg.OutputDir = filepath.Join(cfg.OutputDir, result.Directory)
	loadCfg.BackendConfigFile = filepath.Join(cfg.OutputDir, "scenarios", s.Name+".json")
	loadCfg.MeasuredStart = func(t time.Time) { anchor <- t }
	load, err = inferenceload.Run(ctx, loadCfg)
	stopEvents()
	eventErr := <-eventDone
	result.Measured = load.Measured
	if err == nil && s.Failure != nil && eventErr != nil {
		err = fmt.Errorf("failure schedule did not finish inside measurement: %w", eventErr)
	}
	if _, e := os.Stat(loadCfg.OutputDir); e == nil {
		err = errors.Join(err, writeJSON(filepath.Join(loadCfg.OutputDir, "events.json"), f.events), writeJSON(filepath.Join(loadCfg.OutputDir, "endpoints.json"), f.roles))
	}
	if err == nil {
		result.Analysis, err = analyze(load, f.roles, f.events, s.Failure != nil)
	}
	return result, load, err
}
