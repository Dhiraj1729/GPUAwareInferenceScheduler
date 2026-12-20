package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

const maxResponseBytes int64 = 128 << 10

type EndpointSource interface{ Endpoints() []Endpoint }

type ServerConfig struct {
	RequestTimeout time.Duration
	MaxInFlight    int
	Policy         string
}

func DefaultServerConfig() ServerConfig {
	return ServerConfig{RequestTimeout: 10 * time.Second, MaxInFlight: 128, Policy: RoundRobin}
}

type Server struct {
	source    EndpointSource
	router    *Router
	cfg       ServerConfig
	client    *http.Client
	transport *http.Transport
	slots     chan struct{}
	stopping  atomic.Bool
}

func NewServer(source EndpointSource, cfg ServerConfig) (*Server, error) {
	if err := validatePolicy(cfg.Policy); err != nil {
		return nil, err
	}
	if source == nil || cfg.RequestTimeout <= 0 || cfg.RequestTimeout > 30*time.Second || cfg.MaxInFlight < 1 || cfg.MaxInFlight > 128 {
		return nil, fmt.Errorf("source, request timeout (0..30s) and concurrency (1..128) are required")
	}
	routingCfg := DefaultRoutingConfig()
	if cfg.Policy != "" {
		routingCfg.Policy = cfg.Policy
	}
	router, err := NewRouter(source, routingCfg)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy:              nil, // Requests go directly to pod IPs, never an environment proxy.
		DialContext:        (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		DisableCompression: true, MaxIdleConns: 128, MaxIdleConnsPerHost: 8, MaxConnsPerHost: cfg.MaxInFlight,
		IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: cfg.RequestTimeout,
		MaxResponseHeaderBytes: 16 << 10,
	}
	client := &http.Client{Transport: transport, Timeout: cfg.RequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Server{source: source, router: router, cfg: cfg, client: client, transport: transport, slots: make(chan struct{}, cfg.MaxInFlight)}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := "GET"
	switch r.URL.Path {
	case "/healthz", "/readyz":
	case "/inference":
		method = "POST"
	default:
		writeJSON(w, 404, map[string]string{"error": "not found"})
		return
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if r.URL.Path == "/healthz" {
		writeJSON(w, 200, map[string]string{"status": "ok"})
		return
	}
	if r.URL.Path == "/readyz" {
		if s.stopping.Load() || !s.router.Ready() {
			writeJSON(w, 503, map[string]string{"status": "not ready"})
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ready"})
		return
	}
	if s.stopping.Load() {
		writeJSON(w, 503, map[string]string{"error": "gateway shutting down"})
		return
	}
	// Bring forward the admission safety bound: even bootstrap forwarding must
	// not create an unbounded internal queue or unbounded upstream connections.
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		w.Header().Set("Retry-After", "1")
		writeJSON(w, 429, map[string]string{"error": "gateway capacity exhausted"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.RequestTimeout)
	defer cancel()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mockinference.MaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, 413, map[string]string{"error": "request too large"})
		} else {
			writeJSON(w, 400, map[string]string{"error": "cannot read request"})
		}
		return
	}
	request, err := mockinference.DecodeRequest(body)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if ctx.Err() != nil {
		writeJSON(w, 504, map[string]string{"error": "request canceled or timed out"})
		return
	}
	selected, complete, err := s.router.Select(request.WorkUnits())
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	defer complete()
	w.Header().Set("X-Inference-Backend", selected.ID())
	w.Header().Set("X-Routing-Policy", s.router.cfg.Policy)
	upstream, err := http.NewRequestWithContext(ctx, "POST", selected.URL()+"/inference", bytes.NewReader(body))
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "invalid backend endpoint"})
		return
	}
	upstream.Header.Set("Content-Type", "application/json")
	// Do not pass credentials, client Host, hop-by-hop headers, or idempotency
	// headers through to a discovered pod. There is no retry loop for POSTs.
	response, err := s.client.Do(upstream)
	if err != nil {
		s.forwardError(w, err)
		return
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		writeJSON(w, 502, map[string]string{"error": "backend redirect refused"})
		return
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		s.forwardError(w, err)
		return
	}
	if int64(len(data)) > maxResponseBytes {
		writeJSON(w, 502, map[string]string{"error": "backend response too large"})
		return
	}
	// Copy only the API headers required by the existing inference contract.
	for _, name := range []string{"Content-Type", "Retry-After"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(data)
}

func (s *Server) forwardError(w http.ResponseWriter, err error) {
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || (errors.As(err, &networkError) && networkError.Timeout()) {
		writeJSON(w, 504, map[string]string{"error": "backend request canceled or timed out"})
		return
	}
	writeJSON(w, 502, map[string]string{"error": "backend request failed"})
}

func (s *Server) Close() {
	s.stopping.Store(true)
	s.router.Close()
	s.transport.CloseIdleConnections()
}

func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	defer s.Close()
	pollCtx, stopPoll := context.WithCancel(ctx)
	pollDone := make(chan struct{})
	go func() { defer close(pollDone); s.router.Run(pollCtx) }()
	defer func() { stopPoll(); <-pollDone }()
	server := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: s.cfg.RequestTimeout + 5*time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	defer server.Close()
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		s.stopping.Store(true)
		log.Print("gateway shutdown: admission stopped; draining active requests")
		drainCtx, cancel := context.WithTimeout(context.Background(), s.cfg.RequestTimeout+2*time.Second)
		defer cancel()
		if err := server.Shutdown(drainCtx); err != nil {
			_ = server.Close()
			<-done
			return fmt.Errorf("gateway shutdown: %w", err)
		}
		log.Print("gateway shutdown: active requests drained")
		err := <-done
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
