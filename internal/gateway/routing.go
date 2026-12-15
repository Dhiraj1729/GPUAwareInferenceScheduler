package gateway

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

const (
	RoundRobin = "round_robin"
	LeastQueue = "least_queue"
	Weighted   = "weighted"
)

var ErrNoEligibleBackend = errors.New("no eligible backends with fresh discovery and stats")

func validatePolicy(policy string) error {
	if policy != "" && policy != RoundRobin && policy != LeastQueue && policy != Weighted {
		return fmt.Errorf("unsupported routing policy %q: currently implemented: %s, %s, %s", policy, RoundRobin, LeastQueue, Weighted)
	}
	return nil
}

type RoutingConfig struct {
	Policy          string
	RefreshInterval time.Duration
	MaxAge          time.Duration
	StatsTimeout    time.Duration
	Workers         int
}

func DefaultRoutingConfig() RoutingConfig {
	return RoutingConfig{Policy: RoundRobin, RefreshInterval: 250 * time.Millisecond, MaxAge: time.Second, StatsTimeout: 500 * time.Millisecond, Workers: 8}
}

type backendState struct {
	member     bool
	epoch      uint64
	stats      mockinference.Stats
	observedAt time.Time
	// Aggregate reservations avoid retaining an object per completed request.
	// pending includes in-flight requests and completions not yet acknowledged
	// by a poll that began AFTER those requests completed.
	inFlight, pending, pendingWork, completed, completedWork int
}

type sampleToken struct {
	state                    *backendState
	epoch                    uint64
	startedAt                time.Time
	completed, completedWork int
}

type Router struct {
	source     EndpointSource
	cfg        RoutingConfig
	transport  *http.Transport
	client     *http.Client
	fetchStats func(context.Context, Endpoint) (mockinference.Stats, error)
	now        func() time.Time
	refreshMu  sync.Mutex
	mu         sync.Mutex // Selection, cursor, reservations and sample publication are atomic.
	states     map[string]*backendState
	last       Endpoint
	hasLast    bool
	closed     bool
	rng        *rand.Rand // Accessed only under mu; tests can seed it before use.
}

func NewRouter(source EndpointSource, cfg RoutingConfig) (*Router, error) {
	if err := validatePolicy(cfg.Policy); err != nil {
		return nil, err
	}
	if source == nil || cfg.RefreshInterval <= 0 || cfg.MaxAge <= cfg.RefreshInterval || cfg.StatsTimeout <= 0 || cfg.StatsTimeout >= cfg.MaxAge || cfg.Workers < 1 || cfg.Workers > 8 {
		return nil, fmt.Errorf("routing requires a source, positive bounded stats intervals and 1..8 workers")
	}
	if cfg.Policy == "" {
		cfg.Policy = RoundRobin
	}
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: cfg.StatsTimeout, KeepAlive: 30 * time.Second}).DialContext,
		DisableCompression: true, MaxIdleConns: cfg.Workers, MaxIdleConnsPerHost: 1, MaxConnsPerHost: cfg.Workers,
		IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: cfg.StatsTimeout, MaxResponseHeaderBytes: 16 << 10}
	r := &Router{source: source, cfg: cfg, transport: transport, client: &http.Client{Transport: transport, Timeout: cfg.StatsTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, now: time.Now, states: map[string]*backendState{}}
	r.fetchStats = r.getStats
	r.rng = rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
	return r, nil
}

// syncMembers runs under mu. Retired states survive only while a local request
// is in flight, so a temporary readiness gap cannot lose its reservation.
func (r *Router) syncMembers(endpoints []Endpoint) {
	current := make(map[string]struct{}, len(endpoints))
	for _, e := range endpoints {
		current[e.ID()] = struct{}{}
	}
	for id, state := range r.states {
		if _, ok := current[id]; ok {
			continue
		}
		if state.member {
			state.member = false
			state.epoch++
			state.observedAt = time.Time{}
			state.pending -= state.completed
			state.pendingWork -= state.completedWork
			state.completed = 0
			state.completedWork = 0
		}
		if state.inFlight == 0 {
			delete(r.states, id)
		}
	}
	for id := range current {
		state := r.states[id]
		if state == nil {
			r.states[id] = &backendState{member: true, epoch: 1}
			continue
		}
		if !state.member {
			state.member = true
			state.epoch++
		}
	}
}

func (r *Router) fresh(state *backendState, now time.Time) bool {
	return state != nil && state.member && !state.observedAt.IsZero() && now.Sub(state.observedAt) < r.cfg.MaxAge && state.stats.Ready
}

// Ready describes usable backend observations, independent of momentary load.
// Saturating all backend queues does not cause gateway readiness flapping.
func (r *Router) Ready() bool {
	endpoints := r.source.Endpoints()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.syncMembers(endpoints)
	now := r.now()
	for _, e := range endpoints {
		if r.fresh(r.states[e.ID()], now) {
			return true
		}
	}
	return false
}

// Select reserves admission and advances the cursor once, under a single lock.
// RR uses stats only for eligibility. Least queue ranks outstanding request
// counts; cyclic traversal gives equal scores rotating, deterministic tie breaks.
// Weighted samples proportional to capacity/service/load weights in stable order.
func (r *Router) Select(units int) (Endpoint, func(), error) {
	endpoints := slices.Clone(r.source.Endpoints())
	slices.SortFunc(endpoints, compareEndpoints)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || units < 1 || units > 256 || len(endpoints) > maxEndpoints {
		return Endpoint{}, nil, ErrNoEligibleBackend
	}
	r.syncMembers(endpoints)
	start := 0
	if r.hasLast && r.cfg.Policy != Weighted {
		start = sort.Search(len(endpoints), func(i int) bool { return compareEndpoints(endpoints[i], r.last) > 0 })
		if start == len(endpoints) {
			start = 0
		}
	}
	now := r.now()
	chosen, bestOutstanding := -1, 0
	var weights [maxEndpoints]float64
	totalWeight := 0.0
	for i := 0; i < len(endpoints); i++ {
		index := (start + i) % len(endpoints)
		e := endpoints[index]
		state := r.states[e.ID()]
		if !r.fresh(state, now) || units > state.stats.MaxWorkUnits {
			continue
		}
		outstanding := state.stats.ActiveRequests + state.stats.QueuedRequests + state.pending
		if outstanding >= state.stats.Capacity+state.stats.QueueCapacity {
			continue
		}
		if r.cfg.Policy == Weighted {
			weights[index] = backendWeight(state.stats, state.pendingWork, units)
			totalWeight += weights[index]
			continue
		}
		if chosen < 0 || outstanding < bestOutstanding {
			chosen, bestOutstanding = index, outstanding
		}
		if r.cfg.Policy == RoundRobin {
			break
		}
	}
	if r.cfg.Policy == Weighted && totalWeight > 0 {
		point := r.rng.Float64() * totalWeight
		for index, weight := range weights[:len(endpoints)] {
			if weight <= 0 {
				continue
			}
			chosen = index // Last positive weight is a floating-point roundoff fallback.
			point -= weight
			if point < 0 {
				break
			}
		}
	}
	if chosen < 0 {
		return Endpoint{}, nil, ErrNoEligibleBackend
	}
	e := endpoints[chosen]
	state := r.states[e.ID()]
	state.inFlight++
	state.pending++
	state.pendingWork += units
	r.last = e
	r.hasLast = true
	var once sync.Once
	complete := func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.closed || r.states[e.ID()] != state {
				return
			}
			state.inFlight--
			state.completed++
			state.completedWork += units
			if !state.member && state.inFlight == 0 {
				delete(r.states, e.ID())
			}
		})
	}
	return e, complete, nil
}

func (r *Router) beginSample(e Endpoint) (sampleToken, bool) {
	endpoints := r.source.Endpoints()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return sampleToken{}, false
	}
	r.syncMembers(endpoints)
	state := r.states[e.ID()]
	if state == nil || !state.member {
		return sampleToken{}, false
	}
	return sampleToken{state: state, epoch: state.epoch, startedAt: r.now(), completed: state.completed, completedWork: state.completedWork}, true
}

func (r *Router) publish(e Endpoint, token sampleToken, stats mockinference.Stats) {
	endpoints := r.source.Endpoints()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.syncMembers(endpoints)
	state := r.states[e.ID()]
	if state != token.state || !state.member || state.epoch != token.epoch {
		return
	}
	state.stats = stats
	state.observedAt = token.startedAt
	// Only completions known before this GET began can be retired. Work still
	// in flight, or completed during the poll, stays conservatively reserved.
	state.pending -= token.completed
	state.pendingWork -= token.completedWork
	state.completed -= token.completed
	state.completedWork -= token.completedWork
}

// Refresh runs one wave with a fixed worker pool. Slow pools can exceed the
// nominal tick interval; waves never overlap and each sample expires separately.
func (r *Router) Refresh(ctx context.Context) error {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	endpoints := r.source.Endpoints()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return fmt.Errorf("routing is stopped")
	}
	if len(endpoints) > maxEndpoints {
		r.mu.Unlock()
		return fmt.Errorf("backend pool exceeds %d pods", maxEndpoints)
	}
	r.syncMembers(endpoints)
	r.mu.Unlock()
	jobs := make(chan Endpoint)
	var wg sync.WaitGroup
	var failures atomic.Int32
	for i := 0; i < min(r.cfg.Workers, len(endpoints)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range jobs {
				if ctx.Err() != nil {
					continue
				}
				token, ok := r.beginSample(e)
				if !ok {
					continue
				}
				stats, err := r.fetchStats(ctx, e)
				if err != nil || validateStats(stats) != nil {
					failures.Add(1)
					continue
				}
				r.publish(e, token, stats)
			}
		}()
	}
dispatch:
	for _, e := range endpoints {
		select {
		case jobs <- e:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if failures.Load() > 0 {
		return fmt.Errorf("%d backend stats samples failed", failures.Load())
	}
	return nil
}

func (r *Router) Run(ctx context.Context) {
	defer r.Close()
	ticker := time.NewTicker(r.cfg.RefreshInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := r.Refresh(ctx); err != nil && ctx.Err() == nil {
			log.Printf("gateway routing stats: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Router) Close() {
	r.mu.Lock()
	r.closed = true
	r.states = nil
	r.mu.Unlock()
	r.transport.CloseIdleConnections()
}
