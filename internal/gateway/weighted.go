package gateway

import "github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"

// backendWeight uses validated stats and units in [1,256]. Work units measure
// prompt bytes, not tokens. Service time is a configured CPU-only simulation.
// C = concurrent slots, T = max(1, base_ms + unit_ms*u),
// O = active work + queued work + unacknowledged local work.
// W = C / (T * (1 + O/(C*u))). Simulated occupancy is derived from active
// request count and is not counted again; memory is not modeled in v1.
func backendWeight(stats mockinference.Stats, pendingWork, units int) float64 {
	capacity := float64(stats.Capacity)
	serviceMS := float64(max(1, stats.BaseDelayMS+stats.WorkUnitDelayMS*units))
	work := float64(stats.ActiveWorkUnits + stats.QueuedWorkUnits + pendingWork)
	return capacity / (serviceMS * (1 + work/(capacity*float64(units))))
}
