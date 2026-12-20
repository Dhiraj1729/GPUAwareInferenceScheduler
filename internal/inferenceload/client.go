package inferenceload

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
)

func validBackend(identity string) bool {
	if len(identity) > 1024 {
		return false
	}
	pod, address, ok := strings.Cut(identity, "@")
	parts := strings.Split(pod, "/")
	if !ok || len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" || strings.IndexFunc(part, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
		}) >= 0 {
			return false
		}
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if _, err := netip.ParseAddr(host); err != nil {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n <= 65535
}

func clipped(s string, limit int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) > limit {
		for !utf8.RuneStart(s[limit]) {
			limit--
		}
		return s[:limit] + "..."
	}
	return s
}

func (o *observation) fail(kind, message string, invalid bool) {
	if o.Error == "" {
		o.ErrorKind = kind
		o.Error = clipped(message, 1024)
	} else {
		o.Error = clipped(o.Error+"; "+message, 1024)
	}
	o.Invalid = o.Invalid || invalid
}

func (o *observation) headers(h http.Header, expected string) {
	o.Backend = clipped(h.Get("X-Inference-Backend"), 1024)
	o.Policy = clipped(h.Get("X-Routing-Policy"), 64)
	// Pre-dispatch 429/503 responses legitimately have neither header. Once
	// either identity is supplied, both must describe this gateway's dispatch.
	required := o.Status >= 200 && o.Status < 300 || o.Backend != "" || o.Policy != ""
	if required && (len(h.Values("X-Routing-Policy")) != 1 || len(h.Values("X-Inference-Backend")) != 1 || o.Policy != expected || !validBackend(o.Backend)) {
		o.fail("contract", "missing/invalid backend identity or routing policy mismatch", true)
	}
}

func observe(ctx context.Context, client *http.Client, cfg Config, id, size int) (row observation) {
	row.ID, row.PromptBytes, row.WorkUnits = id, size, (size+255)/256
	started := time.Now()
	row.StartedAt = started.UTC()
	defer func() {
		finished := time.Now()
		row.FinishedAt = finished.UTC()
		row.LatencyMS = float64(finished.Sub(started)) / float64(time.Millisecond)
	}()
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	body, err := json.Marshal(mockinference.Request{Prompt: strings.Repeat("x", size)})
	if err != nil {
		row.fail("request", err.Error(), true)
		return row
	}
	req, err := http.NewRequestWithContext(ctx, "POST", cfg.URL, bytes.NewReader(body))
	if err != nil {
		row.fail("request", err.Error(), true)
		return row
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if response != nil {
		defer response.Body.Close()
		row.Status = response.StatusCode
		row.headers(response.Header, cfg.Policy)
	}
	if err != nil {
		row.networkError(err)
		return row
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		row.networkError(err)
		return row
	}
	if len(data) > maxResponseBytes {
		row.fail("response", "response exceeds 128 KiB", true)
		return row
	}
	if row.Status < 200 || row.Status >= 300 {
		row.fail("http", fmt.Sprintf("HTTP %d", row.Status), false)
		return row
	}
	var result struct {
		Response *string `json:"response"`
		Devices  *string `json:"devices"`
	}
	if err := json.Unmarshal(data, &result); err != nil || result.Response == nil || result.Devices == nil {
		row.fail("contract", "successful response must contain JSON string response and devices fields", true)
	}
	return row
}

func (o *observation) networkError(err error) {
	kind := "transport"
	var netError net.Error
	if errors.Is(err, context.Canceled) {
		kind = "canceled"
	} else if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netError) && netError.Timeout() {
		kind = "timeout"
	}
	o.fail(kind, err.Error(), false)
}
