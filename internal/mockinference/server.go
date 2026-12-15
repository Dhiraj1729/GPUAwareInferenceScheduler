// Package mockinference serves deterministic CPU-only responses and simulated load.
package mockinference

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := "GET"
	switch r.URL.Path {
	case "/healthz", "/readyz", "/device", "/stats":
	case "/inference":
		method = "POST"
	default:
		reply(w, 404, map[string]string{"error": "not found"})
		return
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		reply(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	switch r.URL.Path {
	case "/healthz":
		reply(w, 200, map[string]string{"status": "ok"})
	case "/readyz":
		if !s.Stats().Ready {
			reply(w, 503, map[string]string{"status": "not ready"})
			return
		}
		reply(w, 200, map[string]string{"status": "ready"})
	case "/device":
		reply(w, 200, map[string]string{"devices": s.devices})
	case "/stats":
		reply(w, 200, s.Stats())
	case "/inference":
		s.inference(w, r)
	}
}

func (s *Server) inference(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if !s.Stats().Ready {
		s.reject()
		reply(w, 503, map[string]string{"error": errNotReady.Error()})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			reply(w, 413, map[string]string{"error": "request too large"})
		} else {
			reply(w, 400, map[string]string{"error": "cannot read request"})
		}
		return
	}
	request, err := DecodeRequest(body)
	if err != nil {
		reply(w, 400, map[string]string{"error": err.Error()})
		return
	}
	units := request.WorkUnits()
	if units > s.sim.MaxWorkUnits {
		s.reject()
		reply(w, 413, map[string]string{"error": "prompt exceeds simulated work limit"})
		return
	}
	if ctx.Err() != nil {
		reply(w, 504, map[string]string{"error": "request canceled or timed out"})
		return
	}
	admittedAt := time.Now()
	a, err := s.admit(units)
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, errOverload) {
			status = http.StatusTooManyRequests
			w.Header().Set("Retry-After", "1")
		}
		reply(w, status, map[string]string{"error": err.Error()})
		return
	}
	finished := false
	defer func() {
		if !finished {
			s.finish(a, false, admittedAt)
		}
	}()
	select {
	case <-a.granted:
		if a.err != nil {
			reply(w, 503, map[string]string{"error": a.err.Error()})
			return
		}
	case <-ctx.Done():
		reply(w, 504, map[string]string{"error": "request canceled or timed out"})
		return
	}
	timer := time.NewTimer(s.sim.ServiceTime(units))
	defer timer.Stop()
	select {
	case <-timer.C:
		if ctx.Err() != nil {
			reply(w, 504, map[string]string{"error": "request canceled or timed out"})
			return
		}
		s.finish(a, true, admittedAt)
		finished = true
		reply(w, 200, map[string]string{"response": "mock: " + request.Prompt, "devices": s.devices})
	case <-ctx.Done():
		reply(w, 504, map[string]string{"error": "request canceled or timed out"})
	}
}

// Serve owns listener lifecycle, rejects waiting work and drains active handlers.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	server := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		s.stopAdmission()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		s.stopAdmission()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			<-done
			return fmt.Errorf("shutdown: %w", err)
		}
		err := <-done
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func Run(ctx context.Context, cfg Config) error {
	if cfg.Port < 1 || cfg.Port > 65535 {
		return fmt.Errorf("invalid port %d", cfg.Port)
	}
	sim := DefaultSimulation()
	if cfg.Simulation != nil {
		sim = *cfg.Simulation
	}
	s, err := NewWithSimulation(cfg.Devices, sim)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	return s.Serve(ctx, listener)
}
