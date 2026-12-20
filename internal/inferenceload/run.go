package inferenceload

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Settings struct {
	URL           string         `json:"url"`
	Policy        string         `json:"policy"`
	Scenario      string         `json:"scenario"`
	Environment   string         `json:"environment"`
	Requests      int            `json:"requests"`
	Warmup        int            `json:"warmup"`
	Concurrency   int            `json:"concurrency"`
	Rate          float64        `json:"requests_per_second"`
	Timeout       string         `json:"timeout"`
	WarmupPause   string         `json:"warmup_pause"`
	Seed          uint64         `json:"seed"`
	PromptBytes   []int          `json:"prompt_bytes"`
	Generator     string         `json:"generator"`
	BackendConfig *BackendConfig `json:"backend_config"`
}

type Report struct {
	SchemaVersion      int               `json:"schema_version"`
	StartedAt          time.Time         `json:"started_at"`
	FinishedAt         time.Time         `json:"finished_at"`
	OutputDir          string            `json:"output_dir"`
	Settings           Settings          `json:"settings"`
	Warmup             PhaseSummary      `json:"warmup"`
	Measured           PhaseSummary      `json:"measured"`
	ValidForComparison bool              `json:"valid_for_comparison"`
	RunError           string            `json:"run_error"`
	ArtifactSHA256     map[string]string `json:"artifact_sha256"`
}

type csvArtifact struct {
	file   *os.File
	writer *csv.Writer
	digest hash.Hash
}

func openCSV(path string) (*csvArtifact, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return nil, err
	}
	digest := sha256.New()
	w := csv.NewWriter(io.MultiWriter(f, digest))
	err = w.Write(csvHeader)
	w.Flush()
	if err == nil {
		err = w.Error()
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &csvArtifact{file: f, writer: w, digest: digest}, nil
}

func (a *csvArtifact) close() error {
	a.writer.Flush()
	err := a.writer.Error()
	if closeErr := a.file.Close(); err == nil {
		err = closeErr
	}
	return err
}

// Run streams rows as requests finish. Only latency samples and bounded summary
// maps are retained, not request/response bodies or a record per planned job.
func Run(ctx context.Context, cfg Config) (Report, error) {
	var report Report
	if err := cfg.Validate(); err != nil {
		return report, err
	}
	backendConfig, err := readBackendConfig(cfg.BackendConfigFile)
	if err != nil {
		return report, fmt.Errorf("backend-config: %w", err)
	}
	dir, err := filepath.Abs(cfg.OutputDir)
	if err != nil {
		return report, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return report, err
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		return report, fmt.Errorf("create new output directory (existing results are never overwritten): %w", err)
	}
	warmup, err := openCSV(filepath.Join(dir, "warmup.csv"))
	if err != nil {
		return report, err
	}
	measured, err := openCSV(filepath.Join(dir, "requests.csv"))
	if err != nil {
		_ = warmup.close()
		return report, err
	}
	report = Report{SchemaVersion: 1, StartedAt: time.Now().UTC(), OutputDir: dir,
		Settings: Settings{URL: cfg.URL, Policy: cfg.Policy, Scenario: cfg.Scenario, Environment: cfg.Environment,
			Requests: cfg.Requests, Warmup: cfg.Warmup, Concurrency: cfg.Concurrency, Rate: cfg.Rate, Timeout: cfg.Timeout.String(),
			WarmupPause: cfg.WarmupPause.String(), Seed: cfg.Seed, PromptBytes: append([]int(nil), cfg.PromptBytes...),
			Generator: GeneratorVersion, BackendConfig: backendConfig}, ArtifactSHA256: map[string]string{}}
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: min(cfg.Timeout, 2*time.Second), KeepAlive: 30 * time.Second}).DialContext,
		DisableCompression: true, MaxConnsPerHost: cfg.Concurrency, MaxIdleConns: cfg.Concurrency,
		MaxIdleConnsPerHost: cfg.Concurrency, IdleConnTimeout: 30 * time.Second,
		TLSHandshakeTimeout: min(cfg.Timeout, 10*time.Second), ResponseHeaderTimeout: cfg.Timeout, MaxResponseHeaderBytes: 16 << 10}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: cfg.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	report.Warmup, err = runPhase(ctx, client, cfg, "warmup", cfg.Warmup, warmup.writer)
	if err == nil && cfg.Warmup > 0 && cfg.WarmupPause > 0 {
		timer := time.NewTimer(cfg.WarmupPause)
		select {
		case <-timer.C:
		case <-ctx.Done():
			err = ctx.Err()
		}
		timer.Stop()
	}
	if err == nil {
		report.Measured, err = runPhase(ctx, client, cfg, "measured", cfg.Requests, measured.writer)
	} else {
		report.Measured = newAccumulator(cfg.Requests).finish(0, false)
	}
	for name, artifact := range map[string]*csvArtifact{"warmup.csv": warmup, "requests.csv": measured} {
		if closeErr := artifact.close(); closeErr != nil && err == nil {
			err = fmt.Errorf("write %s: %w", name, closeErr)
		}
		report.ArtifactSHA256[name] = hex.EncodeToString(artifact.digest.Sum(nil))
	}
	report.ValidForComparison = err == nil && report.Measured.Complete && report.Measured.ContractErrors == 0 && report.Warmup.ContractErrors == 0 && report.Measured.BackendOverflow == 0 && report.Warmup.BackendOverflow == 0 && report.Measured.PolicyConfirmed > 0
	if err == nil && !report.ValidForComparison {
		err = fmt.Errorf("run cannot be compared: no measured response confirmed the expected gateway policy/backend, or summary identity limit exceeded")
	}
	report.FinishedAt = time.Now().UTC()
	if err != nil {
		report.RunError = err.Error()
	}
	f, fileErr := os.OpenFile(filepath.Join(dir, "summary.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if fileErr == nil {
		encoder := json.NewEncoder(f)
		encoder.SetIndent("", "  ")
		fileErr = encoder.Encode(report)
		if closeErr := f.Close(); fileErr == nil {
			fileErr = closeErr
		}
	}
	if fileErr != nil {
		report.ValidForComparison = false
		err = fmt.Errorf("write summary: %w", fileErr)
		report.RunError = err.Error()
		return report, err
	}
	return report, err
}

type job struct{ id, size int }

func runPhase(ctx context.Context, client *http.Client, cfg Config, phase string, count int, output *csv.Writer) (PhaseSummary, error) {
	acc := newAccumulator(count)
	if count == 0 {
		return acc.finish(0, true), nil
	}
	if err := ctx.Err(); err != nil {
		return acc.finish(0, false), err
	}
	started := time.Now()
	acc.summary.StartedAt = ptrTime(started)
	if phase == "measured" && cfg.MeasuredStart != nil {
		cfg.MeasuredStart(started)
	}
	phaseCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan job)
	results := make(chan observation, cfg.Concurrency)
	workloadHash := make(chan string, 1)
	go func() {
		defer close(jobs)
		stream := uint64(1)
		if phase == "warmup" {
			stream = 2
		}
		rng := rand.New(rand.NewPCG(cfg.Seed, stream))
		digest := sha256.New()
		defer func() { workloadHash <- hex.EncodeToString(digest.Sum(nil)) }()
		var encoded [16]byte
		var next time.Time
		for id := 1; id <= count && phaseCtx.Err() == nil; id++ {
			if !next.IsZero() && time.Until(next) > 0 {
				timer := time.NewTimer(time.Until(next))
				select {
				case <-timer.C:
				case <-phaseCtx.Done():
					timer.Stop()
					return
				}
			}
			j := job{id: id, size: cfg.PromptBytes[rng.IntN(len(cfg.PromptBytes))]}
			select {
			case jobs <- j:
				if cfg.Rate > 0 {
					next = time.Now().Add(time.Duration(float64(time.Second) / cfg.Rate))
				}
				binary.LittleEndian.PutUint64(encoded[:8], uint64(id))
				binary.LittleEndian.PutUint64(encoded[8:], uint64(j.size))
				_, _ = digest.Write(encoded[:])
			case <-phaseCtx.Done():
				return
			}
		}
	}()
	var workers sync.WaitGroup
	for i := 0; i < min(cfg.Concurrency, count); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := range jobs {
				// Even a job canceled immediately after handoff gets its own row.
				results <- observe(phaseCtx, client, cfg, j.id, j.size)
			}
		}()
	}
	go func() { workers.Wait(); close(results) }()
	var runErr error
	for row := range results {
		acc.add(row, cfg.Policy)
		if err := writeRow(output, cfg, phase, row); err != nil && runErr == nil {
			runErr = fmt.Errorf("write %s CSV: %w", phase, err)
			cancel()
		}
		if row.Invalid && runErr == nil {
			runErr = fmt.Errorf("gateway response contract mismatch; comparisons rejected")
			cancel()
		}
	}
	output.Flush()
	if err := output.Error(); err != nil && runErr == nil {
		runErr = fmt.Errorf("flush %s CSV: %w", phase, err)
	}
	if err := ctx.Err(); err != nil && runErr == nil {
		runErr = err
	}
	acc.summary.WorkloadSHA256 = <-workloadHash
	finished := time.Now()
	acc.summary.FinishedAt = ptrTime(finished)
	return acc.finish(finished.Sub(started), runErr == nil && acc.summary.Attempted == count), runErr
}

func ptrTime(t time.Time) *time.Time { t = t.UTC(); return &t }
