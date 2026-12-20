package inferenceload

import (
	"encoding/csv"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

var csvHeader = []string{"policy", "scenario", "request_id", "selected_backend", "latency_ms", "http_status", "error", "response_policy", "prompt_bytes", "work_units", "phase", "error_kind", "started_at", "finished_at"}

type observation struct {
	ID, PromptBytes, WorkUnits, Status int
	Backend, Policy, Error, ErrorKind  string
	LatencyMS                          float64
	Invalid                            bool
	StartedAt, FinishedAt              time.Time
}

func writeRow(w *csv.Writer, cfg Config, phase string, row observation) error {
	return w.Write([]string{cfg.Policy, cfg.Scenario, strconv.Itoa(row.ID), row.Backend,
		strconv.FormatFloat(row.LatencyMS, 'f', 6, 64), strconv.Itoa(row.Status), row.Error, row.Policy,
		strconv.Itoa(row.PromptBytes), strconv.Itoa(row.WorkUnits), phase, row.ErrorKind, timestamp(row.StartedAt), timestamp(row.FinishedAt)})
}

func timestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

type Latencies struct {
	Count int     `json:"count"`
	P50MS float64 `json:"p50_ms"`
	P95MS float64 `json:"p95_ms"`
}

type PhaseSummary struct {
	Requested           int            `json:"requested"`
	Attempted           int            `json:"attempted"`
	Unstarted           int            `json:"unstarted"`
	Successful          int            `json:"successful"`
	Failed              int            `json:"failed"`
	Complete            bool           `json:"complete"`
	StartedAt           *time.Time     `json:"started_at"`
	FinishedAt          *time.Time     `json:"finished_at"`
	ElapsedMS           float64        `json:"elapsed_ms"`
	AttemptsPerSecond   float64        `json:"attempts_per_second"`
	SuccessfulPerSecond float64        `json:"successful_per_second"`
	ErrorRate           float64        `json:"error_rate"`
	AllLatency          *Latencies     `json:"all_attempt_latency"`
	SuccessLatency      *Latencies     `json:"successful_latency"`
	StatusCounts        map[int]int    `json:"http_status_counts"`
	ErrorCounts         map[string]int `json:"error_counts"`
	BackendCounts       map[string]int `json:"backend_counts"`
	BackendOverflow     int            `json:"backend_identity_overflow"`
	Unassigned          int            `json:"attempts_without_backend_identity"`
	ContractErrors      int            `json:"contract_errors"`
	PolicyConfirmed     int            `json:"policy_confirmed_responses"`
	WorkloadSHA256      string         `json:"workload_sha256"`
}

type accumulator struct {
	summary         PhaseSummary
	all, successful []float64
}

func newAccumulator(requests int) *accumulator {
	return &accumulator{summary: PhaseSummary{Requested: requests, Unstarted: requests,
		StatusCounts: map[int]int{}, ErrorCounts: map[string]int{}, BackendCounts: map[string]int{}}}
}

func (a *accumulator) add(row observation, policy string) {
	s := &a.summary
	s.Attempted++
	s.StatusCounts[row.Status]++
	a.all = append(a.all, row.LatencyMS)
	if row.Error == "" && row.Status >= 200 && row.Status < 300 {
		s.Successful++
		a.successful = append(a.successful, row.LatencyMS)
	} else {
		s.Failed++
		s.ErrorCounts[row.ErrorKind]++
	}
	if row.Invalid {
		s.ContractErrors++
	}
	if validBackend(row.Backend) {
		if _, ok := s.BackendCounts[row.Backend]; ok || len(s.BackendCounts) < MaxBackendIDs {
			s.BackendCounts[row.Backend]++
		} else {
			s.BackendOverflow++
		}
		if row.Policy == policy {
			s.PolicyConfirmed++
		}
	} else {
		s.Unassigned++
	}
}

func latencySummary(values []float64) *Latencies {
	if len(values) == 0 {
		return nil
	}
	sort.Float64s(values)
	return &Latencies{Count: len(values), P50MS: values[int(math.Ceil(.50*float64(len(values))))-1], P95MS: values[int(math.Ceil(.95*float64(len(values))))-1]}
}

func (a *accumulator) finish(elapsed time.Duration, complete bool) PhaseSummary {
	s := &a.summary
	s.Complete = complete
	s.Unstarted = s.Requested - s.Attempted
	s.ElapsedMS = float64(elapsed) / float64(time.Millisecond)
	if elapsed > 0 {
		s.AttemptsPerSecond = float64(s.Attempted) / elapsed.Seconds()
		s.SuccessfulPerSecond = float64(s.Successful) / elapsed.Seconds()
	}
	if s.Attempted > 0 {
		s.ErrorRate = float64(s.Failed) / float64(s.Attempted)
	}
	s.AllLatency, s.SuccessLatency = latencySummary(a.all), latencySummary(a.successful)
	return *s
}

// ValidateComparable checks data provenance and settings before cross-policy
// comparisons. It does not infer that a supplied backend file matches a cluster.
func ValidateComparable(a, b Report) error {
	if !a.ValidForComparison || !b.ValidForComparison || a.SchemaVersion != 1 || b.SchemaVersion != 1 {
		return fmt.Errorf("comparison requires complete runs with verified gateway identities")
	}
	x, y := a.Settings, b.Settings
	if x.Environment == "unspecified" || x.Environment != y.Environment || x.BackendConfig == nil || y.BackendConfig == nil || x.BackendConfig.SHA256 != y.BackendConfig.SHA256 {
		return fmt.Errorf("comparison requires the same explicit environment and recorded backend configuration")
	}
	if x.Scenario != y.Scenario || x.Requests != y.Requests || x.Warmup != y.Warmup || x.Concurrency != y.Concurrency || x.Rate != y.Rate || x.Timeout != y.Timeout || x.WarmupPause != y.WarmupPause || x.Seed != y.Seed || x.Generator != y.Generator || !equalSizes(x.PromptBytes, y.PromptBytes) || a.Measured.WorkloadSHA256 != b.Measured.WorkloadSHA256 || a.Warmup.WorkloadSHA256 != b.Warmup.WorkloadSHA256 {
		return fmt.Errorf("comparison workload, seed, timing, warmup or concurrency settings differ")
	}
	return nil
}

func equalSizes(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
