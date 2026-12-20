package inferencebench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/gateway"
	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
	"k8s.io/apimachinery/pkg/types"
)

type pool struct {
	mu        sync.RWMutex
	endpoints []gateway.Endpoint
}

func (p *pool) Endpoints() []gateway.Endpoint {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]gateway.Endpoint(nil), p.endpoints...)
}
func (p *pool) set(e []gateway.Endpoint) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.endpoints = append([]gateway.Endpoint(nil), e...)
}

type backend struct {
	endpoint gateway.Endpoint
	server   *http.Server
	listener net.Listener
	mock     *mockinference.Server
	cancel   context.CancelFunc
	done     chan error
	once     sync.Once
	err      error
}

func startBackend(ctx context.Context, spec BackendSpec, replacement bool) (*backend, error) {
	m, err := mockinference.NewWithSimulation("fake-gpu-"+spec.Name, spec.Simulation)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	host, port, _ := net.SplitHostPort(l.Addr().String())
	n, _ := strconv.Atoi(port)
	uid := "original"
	if replacement {
		uid = "replacement"
	}
	base, cancel := context.WithCancel(ctx)
	b := &backend{mock: m, listener: l, cancel: cancel, done: make(chan error, 1), endpoint: gateway.Endpoint{Namespace: "benchmark", PodName: spec.Name, PodUID: types.UID(spec.Name + "-" + uid), Address: host, Port: int32(n)}}
	b.server = &http.Server{Handler: m, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10, BaseContext: func(net.Listener) context.Context { return base }}
	go func() {
		err := b.server.Serve(l)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		b.done <- err
	}()
	return b, nil
}

func (b *backend) stop() error {
	b.once.Do(func() {
		b.cancel()
		b.err = b.server.Close()
		if err := <-b.done; b.err == nil {
			b.err = err
		}
		deadline := time.Now().Add(time.Second)
		for b.mock.Stats().ActiveRequests+b.mock.Stats().QueuedRequests > 0 {
			if time.Now().After(deadline) {
				b.err = fmt.Errorf("backend handlers did not release capacity")
				break
			}
			time.Sleep(time.Millisecond)
		}
	})
	return b.err
}

type Event struct {
	Kind      string    `json:"kind"`
	PlannedMS float64   `json:"planned_after_measured_start_ms"`
	ActualMS  float64   `json:"actual_after_measured_start_ms"`
	At        time.Time `json:"at"`
	Endpoint  string    `json:"endpoint,omitempty"`
	Active    int       `json:"active_requests,omitempty"`
	Queued    int       `json:"queued_requests,omitempty"`
}

type fixture struct {
	ctx      context.Context
	pool     *pool
	backends []*backend
	server   *gateway.Server
	address  string
	cancel   context.CancelFunc
	done     chan error
	roles    map[string]string
	events   []Event
	anchor   time.Time
}

func startFixture(ctx context.Context, s Scenario, policy string) (f *fixture, err error) {
	f = &fixture{ctx: ctx, pool: &pool{}, roles: map[string]string{}}
	defer func() {
		if err != nil {
			_ = f.close()
		}
	}()
	var endpoints []gateway.Endpoint
	for _, spec := range s.Backends {
		b, e := startBackend(ctx, spec, false)
		if e != nil {
			return f, e
		}
		f.backends = append(f.backends, b)
		endpoints = append(endpoints, b.endpoint)
		f.roles[b.endpoint.ID()] = spec.Name
	}
	f.pool.set(endpoints)
	cfg := gateway.DefaultServerConfig()
	cfg.Policy = policy
	f.server, err = gateway.NewServer(f.pool, cfg)
	if err != nil {
		return f, err
	}
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return f, e
	}
	serveCtx, cancel := context.WithCancel(ctx)
	f.cancel = cancel
	f.done = make(chan error, 1)
	go func() { f.done <- f.server.Serve(serveCtx, l) }()
	f.address = "http://" + l.Addr().String()
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		r, e := client.Get(f.address + "/readyz")
		if e == nil {
			_, _ = io.Copy(io.Discard, r.Body)
			r.Body.Close()
			if r.StatusCode == 200 {
				return f, nil
			}
		}
		select {
		case <-ctx.Done():
			return f, ctx.Err()
		case <-deadline.C:
			return f, fmt.Errorf("gateway did not acquire fresh backend stats")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (f *fixture) close() error {
	var errs []error
	if f.cancel != nil {
		f.cancel()
		errs = append(errs, <-f.done)
		f.cancel = nil
	} else if f.server != nil {
		f.server.Close()
	}
	for _, b := range f.backends {
		errs = append(errs, b.stop())
	}
	return errors.Join(errs...)
}

// All mutation below is owned by the event goroutine. The runner reads events,
// roles and replacement instances only after joining it.
func (f *fixture) failures(ctx context.Context, s Scenario, anchor time.Time) error {
	f.anchor = anchor
	p := s.Failure
	if p == nil {
		return nil
	}
	wait := func(ms int) error {
		t := time.NewTimer(time.Until(anchor.Add(time.Duration(ms) * time.Millisecond)))
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
	old := f.backends[1]
	if err := wait(p.DownMS); err != nil {
		return err
	}
	st := old.mock.Stats()
	at := time.Now()
	f.events = append(f.events, Event{Kind: "backend_down", PlannedMS: float64(p.DownMS), ActualMS: float64(at.Sub(anchor)) / float64(time.Millisecond), At: at.UTC(), Endpoint: old.endpoint.ID(), Active: st.ActiveRequests, Queued: st.QueuedRequests})
	if err := old.stop(); err != nil {
		return err
	}
	if err := wait(p.RemoveMS); err != nil {
		return err
	}
	f.pool.set([]gateway.Endpoint{f.backends[0].endpoint})
	at = time.Now()
	f.events = append(f.events, Event{Kind: "membership_remove", PlannedMS: float64(p.RemoveMS), ActualMS: float64(at.Sub(anchor)) / float64(time.Millisecond), At: at.UTC(), Endpoint: old.endpoint.ID()})
	if err := wait(p.ReplaceMS); err != nil {
		return err
	}
	replacement, err := startBackend(f.ctx, s.Backends[1], true)
	if err != nil {
		return err
	}
	f.backends = append(f.backends, replacement)
	f.roles[replacement.endpoint.ID()] = "backend-b-replacement"
	f.pool.set([]gateway.Endpoint{f.backends[0].endpoint, replacement.endpoint})
	at = time.Now()
	f.events = append(f.events, Event{Kind: "backend_replacement", PlannedMS: float64(p.ReplaceMS), ActualMS: float64(at.Sub(anchor)) / float64(time.Millisecond), At: at.UTC(), Endpoint: replacement.endpoint.ID()})
	return nil
}
