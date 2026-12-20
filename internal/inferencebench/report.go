package inferencebench

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
)

type Statistic struct {
	N        int     `json:"n"`
	Mean     float64 `json:"mean"`
	Median   float64 `json:"median"`
	Min      float64 `json:"min"`
	Max      float64 `json:"max"`
	SampleSD float64 `json:"sample_standard_deviation"`
}

type Comparison struct {
	Scenario            string               `json:"scenario"`
	Policy              string               `json:"policy"`
	Runs                int                  `json:"runs"`
	AttemptsPerSecond   Statistic            `json:"attempts_per_second"`
	SuccessfulPerSecond Statistic            `json:"successful_per_second"`
	ErrorRate           Statistic            `json:"error_rate"`
	AllP50              *Statistic           `json:"all_attempt_p50_ms"`
	AllP95              *Statistic           `json:"all_attempt_p95_ms"`
	SuccessP50          *Statistic           `json:"successful_p50_ms"`
	SuccessP95          *Statistic           `json:"successful_p95_ms"`
	Recovery            *Statistic           `json:"replacement_to_client_success_ms"`
	BackendAssignments  map[string]Statistic `json:"backend_assignment_counts"`
}

func stats(values []float64) Statistic {
	v := append([]float64(nil), values...)
	sort.Float64s(v)
	if len(v) == 0 {
		return Statistic{}
	}
	s := Statistic{N: len(v), Min: v[0], Max: v[len(v)-1]}
	for _, x := range v {
		s.Mean += x
	}
	s.Mean /= float64(len(v))
	s.Median = v[len(v)/2]
	if len(v)%2 == 0 {
		s.Median = (v[len(v)/2-1] + s.Median) / 2
	}
	if len(v) > 1 {
		for _, x := range v {
			s.SampleSD += (x - s.Mean) * (x - s.Mean)
		}
		s.SampleSD = math.Sqrt(s.SampleSD / float64(len(v)-1))
	}
	return s
}

func optionalStats(v []float64) *Statistic {
	if len(v) == 0 {
		return nil
	}
	s := stats(v)
	return &s
}

func aggregate(runs []RunResult) []Comparison {
	groups := map[string][]RunResult{}
	for _, r := range runs {
		if r.Error == "" && r.Measured.Complete {
			key := r.Scenario + "/" + r.Policy
			groups[key] = append(groups[key], r)
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var result []Comparison
	for _, key := range keys {
		group := groups[key]
		c := Comparison{Scenario: group[0].Scenario, Policy: group[0].Policy, Runs: len(group), BackendAssignments: map[string]Statistic{}}
		var attempts, successful, errors, all50, all95, success50, success95, recovery []float64
		roles := map[string]bool{}
		for _, r := range group {
			s := r.Measured
			attempts = append(attempts, s.AttemptsPerSecond)
			successful = append(successful, s.SuccessfulPerSecond)
			errors = append(errors, s.ErrorRate)
			if s.AllLatency != nil {
				all50 = append(all50, s.AllLatency.P50MS)
				all95 = append(all95, s.AllLatency.P95MS)
			}
			if s.SuccessLatency != nil {
				success50 = append(success50, s.SuccessLatency.P50MS)
				success95 = append(success95, s.SuccessLatency.P95MS)
			}
			if r.Analysis.RecoveryMS != nil {
				recovery = append(recovery, *r.Analysis.RecoveryMS)
			}
			for role := range r.Analysis.BackendAssignments {
				roles[role] = true
			}
		}
		c.AttemptsPerSecond, c.SuccessfulPerSecond, c.ErrorRate = stats(attempts), stats(successful), stats(errors)
		c.AllP50, c.AllP95, c.SuccessP50, c.SuccessP95, c.Recovery = optionalStats(all50), optionalStats(all95), optionalStats(success50), optionalStats(success95), optionalStats(recovery)
		for role := range roles {
			var counts []float64
			for _, r := range group {
				counts = append(counts, float64(r.Analysis.BackendAssignments[role]))
			}
			c.BackendAssignments[role] = stats(counts)
		}
		result = append(result, c)
	}
	return result
}

func quantile(s *Statistic) string {
	if s == nil {
		return "—"
	}
	return fmt.Sprintf("%.2f [%.2f, %.2f]", s.Median, s.Min, s.Max)
}

func writeMarkdown(path string, r SuiteReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", "# Local CPU-only routing comparison\n")
	fmt.Fprintf(&b, "Completed: **%t**, %d/%d runs; repetitions requested: %d; measured requests/run: %d; workload seed: %d.\n\n", r.Complete, len(r.Runs), len(r.Plan), r.Config.Repetitions, r.Config.Requests, r.Config.Seed)
	fmt.Fprintf(&b, "Runtime: %s, %s/%s, logical CPUs=%d, GOMAXPROCS=%d. Fresh gateway/backends per run; policy order rotates by repetition. Exact scenario settings are in `scenarios/`; full run plan is `plan.json`.\n\n", r.GoVersion, r.OS, r.Architecture, r.CPUs, r.GoMaxProcs)
	if r.Error != "" {
		fmt.Fprintf(&b, "**Incomplete suite:** %s\n\n", r.Error)
	}
	fmt.Fprintf(&b, "%s\n", "Rates/error fractions are per-run means ± sample SD. Latency/recovery entries are medians of run-level metrics [min, max], in milliseconds; percentiles are not pooled. A dash means no samples.\n")
	fmt.Fprintf(&b, "%s\n", "| Scenario | Policy | Runs | Attempts/s | Successful/s | Error % | All p95 ms | Success p95 ms | Replacement recovery ms |")
	fmt.Fprintf(&b, "%s\n", "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
	for _, c := range r.Comparisons {
		fmt.Fprintf(&b, "| %s | %s | %d | %.2f ± %.2f | %.2f ± %.2f | %.2f ± %.2f | %s | %s | %s |\n", c.Scenario, c.Policy, c.Runs, c.AttemptsPerSecond.Mean, c.AttemptsPerSecond.SampleSD, c.SuccessfulPerSecond.Mean, c.SuccessfulPerSecond.SampleSD, 100*c.ErrorRate.Mean, 100*c.ErrorRate.SampleSD, quantile(c.AllP95), quantile(c.SuccessP95), quantile(c.Recovery))
	}
	fmt.Fprintf(&b, "%s\n", "\n## Assigned backend counts\n\nCounts below include failed dispatched requests; pre-dispatch rejections have no backend. Per-backend successful counts and outage-window observations are retained per run in comparison.json.\n")
	fmt.Fprintf(&b, "%s\n", "| Scenario | Policy | Mean assignments per run |\n| --- | --- | --- |")
	for _, c := range r.Comparisons {
		var names []string
		for name := range c.BackendAssignments {
			names = append(names, name)
		}
		sort.Strings(names)
		var counts []string
		for _, name := range names {
			counts = append(counts, fmt.Sprintf("%s=%.1f", name, c.BackendAssignments[name].Mean))
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", c.Scenario, c.Policy, strings.Join(counts, ", "))
	}
	fmt.Fprintf(&b, "%s\n", "\n## Per-run evidence\n\n| Sequence | Scenario | Policy | Repetition | Raw artifacts |\n| ---: | --- | --- | ---: | --- |")
	for _, run := range r.Runs {
		fmt.Fprintf(&b, "| %d | %s | %s | %d | [summary](%s/summary.json), [CSV](%s/requests.csv), [events](%s/events.json) |\n", run.Sequence, run.Scenario, run.Policy, run.Repetition, run.Directory, run.Directory, run.Directory)
	}
	fmt.Fprintf(&b, "%s\n", "\n## Interpretation and limits\n")
	fmt.Fprintf(&b, "%s\n", "These measurements use actual HTTP gateway/mock code in one Go process on loopback. Endpoint membership is controlled directly; there is no Kubernetes API, physical GPU or inference model. Work is simulated with timers. The load producer is paced with backpressure and no catch-up bursts; achieved rates can be below the offered rate limit. Conservative gateway reservations and polling intervals can cause rejection even when backend slots become free. Fast failures reduce all-attempt latency, so assess successful throughput and success-only latency together with errors.")
	fmt.Fprintf(&b, "%s\n", "\nFailure closes backend-b connections, removes membership after a fixed delay, then creates a new pod UID/socket. Planned and actual event times are retained. Recovery measures replacement membership to the first complete successful client response from that replacement. Failure timing is not identical across policies; host scheduling, request mix at each instant and weighted startup randomness vary. This suite does not isolate unequal capacity from unequal service time, establish statistical significance, or predict real GPU/cluster performance. Scenario families use different offered loads and should not be compared as equivalent workloads. Day 13 adds live Kubernetes validation.")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(b.String())
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}
