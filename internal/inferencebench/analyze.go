package inferencebench

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/inferenceload"
)

type Analysis struct {
	BackendAssignments     map[string]int `json:"backend_assignments"`
	BackendSuccesses       map[string]int `json:"backend_successes"`
	OutageAttempts         int            `json:"outage_window_attempts"`
	OutageFailures         int            `json:"outage_window_failures"`
	HealthyOutageSuccesses int            `json:"healthy_backend_successes_during_outage"`
	RecoveryMS             *float64       `json:"replacement_to_first_client_success_ms"`
	DownToRecoveryMS       *float64       `json:"backend_down_to_replacement_success_ms"`
}

func analyze(report inferenceload.Report, roles map[string]string, events []Event, failure bool) (a Analysis, err error) {
	a.BackendAssignments = map[string]int{}
	a.BackendSuccesses = map[string]int{}
	if !report.ValidForComparison || !report.Measured.Complete {
		return a, fmt.Errorf("invalid/incomplete load observations")
	}
	var down, replaced, first time.Time
	var replacementID string
	if failure {
		if len(events) != 3 || events[0].Kind != "backend_down" || events[1].Kind != "membership_remove" || events[2].Kind != "backend_replacement" {
			return a, fmt.Errorf("missing failure/recovery events")
		}
		down, replaced, replacementID = events[0].At, events[2].At, events[2].Endpoint
		if !events[1].At.After(down) || !replaced.After(events[1].At) {
			return a, fmt.Errorf("failure event order is invalid")
		}
	}
	for _, phase := range []string{"warmup", "measured"} {
		name, expected, stream := "warmup.csv", report.Warmup, uint64(2)
		if phase == "measured" {
			name, expected, stream = "requests.csv", report.Measured, 1
		}
		f, e := os.Open(filepath.Join(report.OutputDir, name))
		if e != nil {
			return a, e
		}
		digest := sha256.New()
		reader := csv.NewReader(io.TeeReader(f, digest))
		header, e := reader.Read()
		if e != nil {
			f.Close()
			return a, e
		}
		index := map[string]int{}
		for i, key := range header {
			index[key] = i
		}
		for _, key := range []string{"request_id", "prompt_bytes", "work_units", "phase", "policy", "response_policy", "selected_backend", "http_status", "latency_ms", "error", "started_at", "finished_at"} {
			if _, ok := index[key]; !ok {
				f.Close()
				return a, fmt.Errorf("CSV missing %s", key)
			}
		}
		get := func(row []string, key string) string { return row[index[key]] }
		sizes := make([]int, expected.Requested+1)
		seen := make([]bool, expected.Requested+1)
		rng := rand.New(rand.NewPCG(report.Settings.Seed, stream))
		for id := 1; id <= expected.Requested; id++ {
			sizes[id] = report.Settings.PromptBytes[rng.IntN(len(report.Settings.PromptBytes))]
		}
		var all, successful []float64
		counts := map[int]int{}
		n := 0
		for {
			row, e := reader.Read()
			if e == io.EOF {
				break
			}
			if e != nil {
				f.Close()
				return a, e
			}
			id, e1 := strconv.Atoi(get(row, "request_id"))
			size, e2 := strconv.Atoi(get(row, "prompt_bytes"))
			units, e3 := strconv.Atoi(get(row, "work_units"))
			status, e4 := strconv.Atoi(get(row, "http_status"))
			latency, e5 := strconv.ParseFloat(get(row, "latency_ms"), 64)
			started, e6 := time.Parse(time.RFC3339Nano, get(row, "started_at"))
			finished, e7 := time.Parse(time.RFC3339Nano, get(row, "finished_at"))
			if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil || e7 != nil || id < 1 || id > expected.Requested || seen[id] || size != sizes[id] || units != (size+255)/256 || math.IsNaN(latency) || math.IsInf(latency, 0) || latency < 0 || finished.Before(started) || get(row, "phase") != phase || get(row, "policy") != report.Settings.Policy {
				f.Close()
				return a, fmt.Errorf("invalid CSV observation in %s", name)
			}
			seen[id] = true
			n++
			all = append(all, latency)
			counts[status]++
			success := status >= 200 && status < 300 && get(row, "error") == ""
			if success {
				successful = append(successful, latency)
			}
			identity := get(row, "selected_backend")
			if identity != "" {
				role, ok := roles[identity]
				if !ok || get(row, "response_policy") != report.Settings.Policy {
					f.Close()
					return a, fmt.Errorf("unknown endpoint or mixed routing policy")
				}
				if phase == "measured" {
					a.BackendAssignments[role]++
					if success {
						a.BackendSuccesses[role]++
					}
				}
			}
			if phase == "measured" && failure {
				if !started.Before(down) && started.Before(replaced) {
					a.OutageAttempts++
					if !success {
						a.OutageFailures++
					}
				}
				if success && roles[identity] == "backend-a" && !finished.Before(down) && finished.Before(replaced) {
					a.HealthyOutageSuccesses++
				}
				if success && identity == replacementID && !finished.Before(replaced) && (first.IsZero() || finished.Before(first)) {
					first = finished
				}
			}
		}
		if e := f.Close(); e != nil {
			return a, e
		}
		if hex.EncodeToString(digest.Sum(nil)) != report.ArtifactSHA256[name] || n != expected.Attempted || len(successful) != expected.Successful || n-len(successful) != expected.Failed {
			return a, fmt.Errorf("CSV hash or totals disagree with summary")
		}
		for status, count := range expected.StatusCounts {
			if counts[status] != count {
				return a, fmt.Errorf("HTTP status totals disagree")
			}
		}
		if !sameQuantiles(all, expected.AllLatency) || !sameQuantiles(successful, expected.SuccessLatency) {
			return a, fmt.Errorf("CSV quantiles disagree with summary")
		}
		if n > 0 {
			planHash := sha256.New()
			var encoded [16]byte
			for id := 1; id <= expected.Requested; id++ {
				if !seen[id] {
					return a, fmt.Errorf("missing attempted request")
				}
				binary.LittleEndian.PutUint64(encoded[:8], uint64(id))
				binary.LittleEndian.PutUint64(encoded[8:], uint64(sizes[id]))
				_, _ = planHash.Write(encoded[:])
			}
			if hex.EncodeToString(planHash.Sum(nil)) != expected.WorkloadSHA256 {
				return a, fmt.Errorf("workload hash mismatch")
			}
		}
	}
	if failure {
		if first.IsZero() || a.HealthyOutageSuccesses == 0 {
			return a, fmt.Errorf("failure scenario did not demonstrate healthy service and replacement recovery")
		}
		r, d := float64(first.Sub(replaced))/float64(time.Millisecond), float64(first.Sub(down))/float64(time.Millisecond)
		a.RecoveryMS, a.DownToRecoveryMS = &r, &d
	}
	return a, nil
}

func sameQuantiles(values []float64, want *inferenceload.Latencies) bool {
	if len(values) == 0 {
		return want == nil
	}
	if want == nil || want.Count != len(values) {
		return false
	}
	sort.Float64s(values)
	return math.Abs(want.P50MS-values[int(math.Ceil(.5*float64(len(values))))-1]) <= .000001 && math.Abs(want.P95MS-values[int(math.Ceil(.95*float64(len(values))))-1]) <= .000001
}
