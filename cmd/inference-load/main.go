package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/inferenceload"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cfg := inferenceload.DefaultConfig()
	flags := flag.NewFlagSet("inference-load", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&cfg.URL, "url", cfg.URL, "Gateway /inference URL")
	flags.StringVar(&cfg.Policy, "policy", cfg.Policy, "Expected gateway policy: round_robin | least_queue | weighted (does not change gateway configuration)")
	flags.StringVar(&cfg.Scenario, "scenario", cfg.Scenario, "Scenario label")
	flags.StringVar(&cfg.Environment, "environment", cfg.Environment, "local | kubernetes | unspecified; a localhost port-forward may still target Kubernetes")
	flags.StringVar(&cfg.OutputDir, "output", "", "New output directory; default work/inference-scheduler/load/<timestamp>-<pid>")
	flags.IntVar(&cfg.Requests, "requests", cfg.Requests, "Measured request attempts (1..1000000)")
	flags.IntVar(&cfg.Warmup, "warmup", cfg.Warmup, "Separate warmup attempts (0..100000)")
	flags.IntVar(&cfg.Concurrency, "concurrency", cfg.Concurrency, "Fixed client workers (1..128)")
	flags.Float64Var(&cfg.Rate, "rate", 0, "Maximum global dispatch rate (0=closed loop; otherwise 0.1..10000 requests/second, no catch-up bursts)")
	flags.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "Per-request timeout, including response body (1ms..1m)")
	flags.DurationVar(&cfg.WarmupPause, "warmup-pause", cfg.WarmupPause, "Pause after warmup, excluded from measured elapsed time (0..30s)")
	flags.Uint64Var(&cfg.Seed, "seed", cfg.Seed, "Deterministic prompt-size seed")
	var sizes string
	flags.StringVar(&sizes, "prompt-bytes", "256,1024,4096", "Comma-separated UTF-8 prompt sizes; sampled uniformly (duplicates supply weighting)")
	flags.StringVar(&cfg.BackendConfigFile, "backend-config", "", "Optional actual backend settings file; UTF-8 <=64 KiB, copied with SHA-256 into summary")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected positional arguments")
		return 2
	}
	cfg.PromptBytes = nil
	for _, value := range strings.Split(sizes, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			fmt.Fprintln(stderr, "prompt-bytes must be a comma-separated list of integer sizes")
			return 2
		}
		cfg.PromptBytes = append(cfg.PromptBytes, n)
	}
	if cfg.OutputDir == "" {
		cfg.OutputDir = filepath.Join("work", "inference-scheduler", "load", fmt.Sprintf("%s-%d", time.Now().UTC().Format("20060102T150405.000000000Z"), os.Getpid()))
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	report, err := inferenceload.Run(ctx, cfg)
	if report.SchemaVersion != 0 {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if writeErr := encoder.Encode(report); writeErr != nil {
			fmt.Fprintln(stderr, "write stdout:", writeErr)
			return 1
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		if ctx.Err() != nil {
			return 130
		}
		return 1
	}
	return 0
}
