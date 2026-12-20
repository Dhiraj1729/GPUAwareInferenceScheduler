// Package inferenceload generates bounded, reproducible inference traffic and
// records complete client-side observations. It performs no Kubernetes writes.
package inferenceload

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

const (
	MaxRequests      = 1_000_000
	MaxConcurrency   = 128
	MaxBackendIDs    = 1024
	MaxPromptBytes   = int(mockinference.MaxBodyBytes) - len(`{"prompt":""}`)
	GeneratorVersion = "ascii-x-pcg-v1"
	maxResponseBytes = 128 << 10
	maxBackendConfig = 64 << 10
)

type Config struct {
	URL, Policy, Scenario, Environment, OutputDir string
	Requests, Warmup, Concurrency                 int
	Timeout, WarmupPause                          time.Duration
	Seed                                          uint64
	PromptBytes                                   []int
	BackendConfigFile                             string
	Rate                                          float64
	// MeasuredStart is an optional in-process experiment hook. It must return
	// promptly and is called once before measured workers start, never in warmup.
	MeasuredStart func(time.Time)
}

func DefaultConfig() Config {
	return Config{
		URL: "http://127.0.0.1:18081/inference", Policy: "round_robin", Scenario: "smoke", Environment: "unspecified",
		Requests: 1000, Concurrency: 8, Timeout: 15 * time.Second, WarmupPause: time.Second,
		Seed: 1, PromptBytes: []int{256, 1024, 4096},
	}
}

func (c Config) Validate() error {
	u, err := url.Parse(c.URL)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || !strings.HasSuffix(u.Path, "/inference") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return fmt.Errorf("url must be an http(s) /inference endpoint without credentials, query or fragment")
	}
	if c.Policy != "round_robin" && c.Policy != "least_queue" && c.Policy != "weighted" {
		return fmt.Errorf("policy must be round_robin, least_queue or weighted")
	}
	if c.Environment != "local" && c.Environment != "kubernetes" && c.Environment != "unspecified" {
		return fmt.Errorf("environment must be local, kubernetes or unspecified")
	}
	if len(c.Scenario) < 1 || len(c.Scenario) > 64 || strings.IndexFunc(c.Scenario, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.')
	}) >= 0 {
		return fmt.Errorf("scenario must contain 1..64 letters, digits, '.', '_' or '-'")
	}
	if c.Requests < 1 || c.Requests > MaxRequests || c.Warmup < 0 || c.Warmup > 100_000 || c.Concurrency < 1 || c.Concurrency > MaxConcurrency {
		return fmt.Errorf("requests must be 1..%d, warmup 0..100000 and concurrency 1..%d", MaxRequests, MaxConcurrency)
	}
	if c.Timeout < time.Millisecond || c.Timeout > time.Minute || c.WarmupPause < 0 || c.WarmupPause > 30*time.Second {
		return fmt.Errorf("timeout must be 1ms..1m and warmup-pause 0..30s")
	}
	if math.IsNaN(c.Rate) || math.IsInf(c.Rate, 0) || c.Rate < 0 || c.Rate > 10000 || c.Rate > 0 && c.Rate < .1 {
		return fmt.Errorf("rate must be 0 (closed loop) or 0.1..10000 requests/second")
	}
	if len(c.PromptBytes) < 1 || len(c.PromptBytes) > 128 {
		return fmt.Errorf("prompt-bytes must contain 1..128 sizes")
	}
	for _, size := range c.PromptBytes {
		if size < 1 || size > MaxPromptBytes {
			return fmt.Errorf("prompt sizes must be 1..%d UTF-8 bytes (including JSON, body <=64 KiB)", MaxPromptBytes)
		}
	}
	if strings.TrimSpace(c.OutputDir) == "" {
		return fmt.Errorf("output directory is required")
	}
	return nil
}

// BackendConfig is user-supplied evidence, never inferred from localhost URLs
// or chart defaults. A null snapshot explicitly means configuration is unknown.
type BackendConfig struct {
	Source  string `json:"source"`
	Content string `json:"content"`
	SHA256  string `json:"sha256"`
}

func readBackendConfig(path string) (*BackendConfig, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBackendConfig+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBackendConfig || !utf8.Valid(data) {
		return nil, fmt.Errorf("backend-config must be UTF-8 text <=64 KiB")
	}
	digest := sha256.Sum256(data)
	return &BackendConfig{Source: path, Content: string(data), SHA256: hex.EncodeToString(digest[:])}, nil
}
