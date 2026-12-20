package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/inferencebench"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cfg := inferencebench.DefaultConfig()
	f := flag.NewFlagSet("inference-bench", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&cfg.OutputDir, "output", "", "New output directory (default work/inference-scheduler/bench/<timestamp>-<pid>)")
	f.IntVar(&cfg.Repetitions, "repetitions", cfg.Repetitions, "Repetitions per policy/scenario, 3..10")
	f.IntVar(&cfg.Requests, "requests", cfg.Requests, "Measured requests per run, 3..100000; failure requires at least 151")
	f.Uint64Var(&cfg.Seed, "seed", cfg.Seed, "Fixed workload seed for all runs")
	f.DurationVar(&cfg.CaseTimeout, "case-timeout", cfg.CaseTimeout, "Per-run lifecycle deadline (5s..15m)")
	var names string
	f.StringVar(&names, "scenarios", "balanced,unequal,overload,failure", "Comma-separated scenario names")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected positional arguments")
		return 2
	}
	cfg.Scenarios = nil
	for _, name := range strings.Split(names, ",") {
		cfg.Scenarios = append(cfg.Scenarios, strings.TrimSpace(name))
	}
	if cfg.OutputDir == "" {
		cfg.OutputDir = filepath.Join("work", "inference-scheduler", "bench", fmt.Sprintf("%s-%d", time.Now().UTC().Format("20060102T150405.000000000Z"), os.Getpid()))
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	report, err := inferencebench.Run(ctx, cfg, stderr)
	if report.SchemaVersion != 0 {
		fmt.Fprintf(stdout, "Local benchmark: %d/%d runs completed; complete=%t\nReport: %s\n", len(report.Runs), len(report.Plan), report.Complete, filepath.Join(report.Config.OutputDir, "comparison.md"))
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
