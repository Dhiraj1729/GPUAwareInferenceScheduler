package mockinference

import (
	"errors"
	"sync"
	"time"
)

var (
	errOverload = errors.New("backend queue full")
	errNotReady = errors.New("shutting down")
)

type admission struct {
	units   int
	active  bool // Includes a reserved slot before its handler wakes up.
	granted chan struct{}
	err     error // Set before granted is closed during shutdown.
}

// Stats is a coherent snapshot. SimulatedGPUBusyPercent is a slot occupancy
// proxy only; the fake device plugin supplies no hardware telemetry.
type Stats struct {
	Ready                   bool    `json:"ready"`
	Simulation              bool    `json:"simulation"`
	Devices                 string  `json:"devices"`
	ActiveRequests          int     `json:"active_requests"`
	QueuedRequests          int     `json:"queued_requests"`
	ActiveWorkUnits         int     `json:"active_work_units"`
	QueuedWorkUnits         int     `json:"queued_work_units"`
	Capacity                int     `json:"capacity"`
	QueueCapacity           int     `json:"queue_capacity"`
	MaxWorkUnits            int     `json:"max_work_units"`
	BaseDelayMS             int     `json:"base_delay_ms"`
	WorkUnitDelayMS         int     `json:"work_unit_delay_ms"`
	CompletedRequests       uint64  `json:"completed_requests"`
	CanceledRequests        uint64  `json:"canceled_requests"`
	RejectedRequests        uint64  `json:"rejected_requests"`
	MeanLatencyMS           float64 `json:"mean_latency_ms"`
	SimulatedGPUBusyPercent float64 `json:"simulated_gpu_busy_percent"`
}

type Server struct {
	devices                          string
	sim                              SimulationConfig
	mu                               sync.Mutex
	ready                            bool
	queue                            []*admission
	active, activeUnits, queuedUnits int
	completed, canceled, rejected    uint64
	latencyTotalMS                   float64
}

func New(devices string) *Server {
	s, _ := NewWithSimulation(devices, DefaultSimulation())
	return s
}

func NewWithSimulation(devices string, sim SimulationConfig) (*Server, error) {
	if err := sim.Validate(); err != nil {
		return nil, err
	}
	return &Server{devices: devices, sim: sim, ready: true}, nil
}

func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := Stats{Ready: s.ready, Simulation: true, Devices: s.devices,
		ActiveRequests: s.active, QueuedRequests: len(s.queue), ActiveWorkUnits: s.activeUnits, QueuedWorkUnits: s.queuedUnits,
		Capacity: s.sim.Concurrency, QueueCapacity: s.sim.QueueCapacity, MaxWorkUnits: s.sim.MaxWorkUnits,
		BaseDelayMS: s.sim.BaseDelayMS, WorkUnitDelayMS: s.sim.WorkUnitDelayMS,
		CompletedRequests: s.completed, CanceledRequests: s.canceled, RejectedRequests: s.rejected,
		SimulatedGPUBusyPercent: 100 * float64(s.active) / float64(s.sim.Concurrency),
	}
	if s.completed > 0 {
		result.MeanLatencyMS = s.latencyTotalMS / float64(s.completed)
	}
	return result
}

func (s *Server) reject() { s.mu.Lock(); s.rejected++; s.mu.Unlock() }

func (s *Server) admit(units int) (*admission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		s.rejected++
		return nil, errNotReady
	}
	if s.active == s.sim.Concurrency && len(s.queue) == s.sim.QueueCapacity {
		s.rejected++
		return nil, errOverload
	}
	a := &admission{units: units, granted: make(chan struct{})}
	if s.active < s.sim.Concurrency {
		s.start(a)
	} else {
		s.queue = append(s.queue, a)
		s.queuedUnits += units
	}
	return a, nil
}

// start and promote are called with mu held. They spawn no goroutines.
func (s *Server) start(a *admission) {
	a.active = true
	s.active++
	s.activeUnits += a.units
	close(a.granted)
}

func (s *Server) finish(a *admission, completed bool, admittedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.err != nil {
		return
	} // Shutdown already rejected this queued entry.
	if a.active {
		s.active--
		s.activeUnits -= a.units
		a.active = false
	} else {
		for i, queued := range s.queue {
			if queued == a {
				copy(s.queue[i:], s.queue[i+1:])
				s.queue[len(s.queue)-1] = nil
				s.queue = s.queue[:len(s.queue)-1]
				s.queuedUnits -= a.units
				break
			}
		}
	}
	if completed {
		s.completed++
		s.latencyTotalMS += float64(time.Since(admittedAt)) / float64(time.Millisecond)
	} else {
		s.canceled++
	}
	if s.ready && len(s.queue) > 0 && s.active < s.sim.Concurrency {
		next := s.queue[0]
		s.queue[0] = nil
		s.queue = s.queue[1:]
		s.queuedUnits -= next.units
		s.start(next)
	}
}

func (s *Server) stopAdmission() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready = false
	for _, a := range s.queue {
		a.err = errNotReady
		s.rejected++
		close(a.granted)
	}
	s.queue = nil
	s.queuedUnits = 0
}
