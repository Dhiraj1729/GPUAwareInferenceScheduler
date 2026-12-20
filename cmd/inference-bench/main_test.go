package main

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
)

func TestCLIValidationAndCancellation(t *testing.T) {
	for _, args := range [][]string{{"-repetitions", "1"}, {"-requests", "10"}, {"-scenarios", "unknown"}, {"-case-timeout", "1s"}, {"extra"}, {"-unknown"}} {
		var out, err bytes.Buffer
		if code := run(context.Background(), args, &out, &err); code != 2 || out.Len() != 0 || err.Len() == 0 {
			t.Fatalf("args=%v code=%d out=%s err=%s", args, code, &out, &err)
		}
	}
	var out, err bytes.Buffer
	if code := run(context.Background(), []string{"-help"}, &out, &err); code != 0 || err.Len() == 0 {
		t.Fatal("help failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	err.Reset()
	if code := run(ctx, []string{"-output", filepath.Join(t.TempDir(), "run"), "-scenarios", "balanced", "-requests", "3"}, &out, &err); code != 130 || out.Len() == 0 {
		t.Fatalf("cancellation=%d %s %s", code, &out, &err)
	}
}
