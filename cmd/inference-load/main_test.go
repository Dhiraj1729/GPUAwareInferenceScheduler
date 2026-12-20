package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/inferenceload"
)

func TestCLIFlagsAndResults(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Inference-Backend", "models/pod/uid@127.0.0.1:8080")
		w.Header().Set("X-Routing-Policy", "weighted")
		_, _ = io.WriteString(w, `{"response":"ok","devices":"fake"}`)
	}))
	defer backend.Close()
	dir := filepath.Join(t.TempDir(), "run")
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-url", backend.URL + "/inference", "-policy", "weighted", "-environment", "local", "-output", dir,
		"-requests", "7", "-warmup", "2", "-warmup-pause", "0s", "-concurrency", "2", "-seed", "42", "-prompt-bytes", "1, 257"}, &stdout, &stderr)
	var report inferenceload.Report
	if code != 0 || json.Unmarshal(stdout.Bytes(), &report) != nil || report.Measured.Attempted != 7 || report.Warmup.Attempted != 2 || report.Settings.Seed != 42 || !report.ValidForComparison {
		t.Fatalf("CLI code=%d stderr=%s stdout=%s", code, &stderr, &stdout)
	}
	for _, name := range []string{"summary.json", "requests.csv", "warmup.csv"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	stdout.Reset()
	stderr.Reset()
	code = run(context.Background(), []string{"-url", backend.URL + "/inference", "-policy", "round_robin", "-requests", "1", "-output", filepath.Join(t.TempDir(), "mismatch")}, &stdout, &stderr)
	if code != 1 || stderr.Len() == 0 || json.Unmarshal(stdout.Bytes(), &report) != nil || report.ValidForComparison || report.Measured.ContractErrors != 1 {
		t.Fatalf("policy mismatch did not fail CLI: %d %s", code, &stderr)
	}
}

func TestCLIInvalidArgumentsAndCancellation(t *testing.T) {
	for _, args := range [][]string{{"-requests", "0"}, {"-concurrency", "129"}, {"-prompt-bytes", "x"}, {"-prompt-bytes", ""}, {"-prompt-bytes", "0"}, {"-policy", "unknown"}, {"-timeout", "0s"}, {"-environment", "gpu"}, {"positional"}, {"-unknown"}} {
		var out, err bytes.Buffer
		if code := run(context.Background(), args, &out, &err); code != 2 || out.Len() != 0 || err.Len() == 0 {
			t.Fatalf("invalid flags %v returned %d stdout=%s stderr=%s", args, code, &out, &err)
		}
	}
	var out, err bytes.Buffer
	if code := run(context.Background(), []string{"-help"}, &out, &err); code != 0 || err.Len() == 0 {
		t.Fatal("help failed")
	}
	out.Reset()
	err.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code := run(ctx, []string{"-output", filepath.Join(t.TempDir(), "canceled"), "-requests", "5"}, &out, &err)
	var report inferenceload.Report
	if code != 130 || json.Unmarshal(out.Bytes(), &report) != nil || report.Measured.Attempted != 0 || report.Measured.Unstarted != 5 || report.ValidForComparison {
		t.Fatalf("canceled CLI lost summary: %d %s %s", code, &err, &out)
	}
}
