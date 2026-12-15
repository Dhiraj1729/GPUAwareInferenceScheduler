package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

const maxStatsBytes int64 = 16 << 10

func (r *Router) getStats(ctx context.Context, e Endpoint) (mockinference.Stats, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.StatsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", e.URL()+"/stats", nil)
	if err != nil {
		return mockinference.Stats{}, err
	}
	response, err := r.client.Do(req)
	if err != nil {
		return mockinference.Stats{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return mockinference.Stats{}, fmt.Errorf("stats HTTP status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxStatsBytes+1))
	if err != nil {
		return mockinference.Stats{}, err
	}
	if int64(len(body)) > maxStatsBytes {
		return mockinference.Stats{}, fmt.Errorf("stats response too large")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return mockinference.Stats{}, err
	}
	// Missing/null load fields must not silently turn into zero (idle) work.
	// Unknown fields are allowed for additive backend API evolution.
	for _, key := range []string{"ready", "simulation", "active_requests", "queued_requests", "active_work_units", "queued_work_units", "capacity", "queue_capacity", "max_work_units", "base_delay_ms", "work_unit_delay_ms", "mean_latency_ms", "simulated_gpu_busy_percent"} {
		value, ok := fields[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return mockinference.Stats{}, fmt.Errorf("stats field %s is missing or null", key)
		}
	}
	var stats mockinference.Stats
	if err := json.Unmarshal(body, &stats); err != nil {
		return mockinference.Stats{}, err
	}
	if err := validateStats(stats); err != nil {
		return mockinference.Stats{}, err
	}
	return stats, nil
}

func validateStats(s mockinference.Stats) error {
	if !s.Simulation || s.Capacity < 1 || s.Capacity > 256 || s.QueueCapacity < 0 || s.QueueCapacity > 4096 || s.MaxWorkUnits < 1 || s.MaxWorkUnits > 256 || s.BaseDelayMS < 0 || s.BaseDelayMS > 1000 || s.WorkUnitDelayMS < 0 || s.WorkUnitDelayMS > 20 {
		return fmt.Errorf("invalid CPU-only backend stats configuration")
	}
	if s.ActiveRequests < 0 || s.ActiveRequests > s.Capacity || s.QueuedRequests < 0 || s.QueuedRequests > s.QueueCapacity || s.ActiveWorkUnits < s.ActiveRequests || s.ActiveWorkUnits > s.ActiveRequests*s.MaxWorkUnits || s.QueuedWorkUnits < s.QueuedRequests || s.QueuedWorkUnits > s.QueuedRequests*s.MaxWorkUnits {
		return fmt.Errorf("inconsistent backend work counters")
	}
	if math.IsNaN(s.MeanLatencyMS) || math.IsInf(s.MeanLatencyMS, 0) || s.MeanLatencyMS < 0 || math.IsNaN(s.SimulatedGPUBusyPercent) || math.IsInf(s.SimulatedGPUBusyPercent, 0) || math.Abs(s.SimulatedGPUBusyPercent-100*float64(s.ActiveRequests)/float64(s.Capacity)) > 1e-6 {
		return fmt.Errorf("invalid simulated backend latency or occupancy")
	}
	return nil
}
