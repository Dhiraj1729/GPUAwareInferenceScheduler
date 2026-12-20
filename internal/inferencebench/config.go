// Package inferencebench runs controlled local CPU-only policy experiments.
package inferencebench

import (
	"fmt"
	"strings"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

var policies = []string{"round_robin", "least_queue", "weighted"}

type Config struct {
	OutputDir   string        `json:"output_dir"`
	Repetitions int           `json:"repetitions"`
	Requests    int           `json:"requests_per_run"`
	Seed        uint64        `json:"workload_seed"`
	Scenarios   []string      `json:"scenarios"`
	CaseTimeout time.Duration `json:"-"`
}

func DefaultConfig() Config {
	return Config{Repetitions: 3, Requests: 240, Seed: 42, Scenarios: []string{"balanced", "unequal", "overload", "failure"}, CaseTimeout: time.Minute}
}

type BackendSpec struct {
	Name       string                         `json:"name"`
	Simulation mockinference.SimulationConfig `json:"simulation"`
}

type FailurePlan struct {
	DownMS    int `json:"backend_down_after_ms"`
	RemoveMS  int `json:"membership_remove_after_ms"`
	ReplaceMS int `json:"replacement_after_ms"`
}

type Scenario struct {
	Name          string        `json:"name"`
	Backends      []BackendSpec `json:"backends"`
	Concurrency   int           `json:"client_concurrency"`
	Rate          float64       `json:"client_dispatch_rate_limit"`
	Warmup        int           `json:"warmup_requests"`
	WarmupPauseMS int           `json:"warmup_pause_ms"`
	Failure       *FailurePlan  `json:"failure_plan,omitempty"`
}

func scenario(name string) (Scenario, error) {
	sim := func(c, q, base, unit int) mockinference.SimulationConfig {
		return mockinference.SimulationConfig{Concurrency: c, QueueCapacity: q, BaseDelayMS: base, WorkUnitDelayMS: unit, MaxWorkUnits: 256}
	}
	s := Scenario{Name: name, Warmup: 12, WarmupPauseMS: 1000}
	var a, b mockinference.SimulationConfig
	switch name {
	case "balanced":
		a, b = sim(2, 16, 25, 2), sim(2, 16, 25, 2)
		s.Concurrency, s.Rate = 8, 60
	case "unequal":
		a, b = sim(4, 16, 15, 1), sim(1, 16, 80, 3)
		s.Concurrency, s.Rate = 12, 80
	case "overload":
		a, b = sim(1, 0, 90, 2), sim(1, 0, 90, 2)
		s.Concurrency, s.Rate = 16, 250
	case "failure":
		a, b = sim(2, 16, 35, 1), sim(2, 16, 35, 1)
		s.Concurrency, s.Rate = 8, 60
		s.Failure = &FailurePlan{DownMS: 750, RemoveMS: 1000, ReplaceMS: 2000}
	default:
		return s, fmt.Errorf("unknown scenario %q", name)
	}
	s.Backends = []BackendSpec{{Name: "backend-a", Simulation: a}, {Name: "backend-b", Simulation: b}}
	return s, nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.OutputDir) == "" || c.Repetitions < 3 || c.Repetitions > 10 || c.Requests < 3 || c.Requests > 100000 || c.CaseTimeout < 5*time.Second || c.CaseTimeout > 15*time.Minute {
		return fmt.Errorf("output is required; repetitions 3..10, requests 3..100000, case-timeout 5s..15m")
	}
	if len(c.Scenarios) < 1 || len(c.Scenarios) > 4 {
		return fmt.Errorf("select 1..4 distinct scenarios")
	}
	seen := map[string]bool{}
	for _, name := range c.Scenarios {
		s, err := scenario(name)
		if err != nil {
			return err
		}
		if seen[name] {
			return fmt.Errorf("duplicate scenario %q", name)
		}
		seen[name] = true
		if s.Failure != nil && float64(c.Requests-1)/s.Rate < float64(s.Failure.ReplaceMS)/1000+.5 {
			return fmt.Errorf("failure scenario needs enough paced requests to extend at least 500ms after replacement (at least 151 requests)")
		}
	}
	return nil
}

type PlannedRun struct {
	Sequence   int    `json:"sequence"`
	Scenario   string `json:"scenario"`
	Policy     string `json:"policy"`
	Repetition int    `json:"repetition"`
}

func plan(c Config) []PlannedRun {
	var result []PlannedRun
	for _, s := range c.Scenarios {
		for rep := 1; rep <= c.Repetitions; rep++ {
			for p := range policies {
				result = append(result, PlannedRun{Sequence: len(result) + 1, Scenario: s, Policy: policies[(p+rep-1)%len(policies)], Repetition: rep})
			}
		}
	}
	return result
}
