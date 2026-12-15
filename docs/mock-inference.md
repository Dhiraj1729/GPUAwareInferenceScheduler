# CPU-only mock inference server

Build with `make build`; the executable is bin/mock-inference. It needs no GPU, CUDA, model weights or network dependency. Configuration is read once at startup and injected into handlers:

| Environment variable | Default | Meaning |
| --- | --- | --- |
| PORT | 8080 | Integer TCP port from 1 to 65535 |
| FAKE_GPU_DEVICES | empty string | Device identity string to report; no allocation is performed |
| SIM_CONCURRENCY | 2 | Maximum active simulated requests, 1–256 |
| SIM_QUEUE_CAPACITY | 16 | Maximum FIFO waiting requests, 0–4096; zero disables waiting |
| SIM_BASE_DELAY_MS | 10 | Base simulated service time in milliseconds, 0–1000 |
| SIM_WORK_UNIT_DELAY_MS | 1 | Added milliseconds per 256 prompt bytes (rounded up), 0–20 |
| SIM_MAX_WORK_UNITS | 256 | Per-request work limit, 1–256 |

## HTTP contract

| Request | Success response |
| --- | --- |
| GET /healthz | 200, `{"status":"ok"}` |
| GET /readyz | 200, `{"status":"ready"}`; 503 during shutdown |
| GET /device | 200, `{"devices":"fake-gpu-0"}` or an empty device string when unset |
| GET /stats | 200, coherent JSON snapshot of lifecycle, capacity, active/queued work, counters and latency |
| POST /inference | `{"prompt":"hello"}` produces 200, `{"response":"mock: hello","devices":"..."}` |

Responses are JSON. Prompt must be a non-whitespace string. Empty/malformed input, unknown fields, wrong types and multiple JSON values return 400. Bodies over 64 KiB return 413. Wrong methods return 405 with Allow; unknown paths return 404. Output is deterministic and echoes the original prompt with a `mock: ` prefix. `/device` preserves the device string exactly, including comma-separated IDs. A successful response demonstrates only mock execution, not physical GPU use.

Service time is `SIM_BASE_DELAY_MS + SIM_WORK_UNIT_DELAY_MS * ceil(UTF8_prompt_bytes/256)` milliseconds, minimum one work unit. Prompts exceeding the configured work limit return 413. Requests join a bounded FIFO when all processing slots are occupied; a full queue returns 429 with Retry-After: 1. Queued/active requests are cancelable and release their slot or queue entry. Cancellation or the 15-second inference deadline returns 504 if a response can still be written. No extra worker goroutine is created per queued request.

The HTTP server bounds header/read/write/idle timeouts and header size. SIGINT/SIGTERM marks readiness false, rejects queued work with 503, stops accepting requests, and drains active handlers for up to eight seconds. On drain timeout it closes the server and exits with an error. Readiness reflects lifecycle and remains ready during saturation. Inference received after shutdown begins returns 503. Invalid simulation settings, PORT or a listen failure produce a nonzero exit.

All `/stats` units and counter semantics are specified in the [design contract](inference-scheduler/design.md). `simulated_gpu_busy_percent` is exactly `100 * active_requests / capacity`; it is a simulated slot occupancy proxy. It does not measure GPU utilization, VRAM or GPU performance. `mean_latency_ms` includes admission queueing and simulated service for completed requests; it excludes network transfer and canceled work.

The operator accepts the same settings through optional `spec.simulation`; the mock AIWorkload chart enables default simulation settings. To use another inference image, set `simulation: null` in chart values. Omitted individual API fields use the backend defaults; explicit zero queue and delay values are retained. See [Helm configuration](helm.md) for an override example.

## Native verification

In terminal A:

```sh
make build
PORT=18080 FAKE_GPU_DEVICES=fake-gpu-0 ./bin/mock-inference
```

In terminal B:

```sh
curl -fsS http://127.0.0.1:18080/healthz
curl -fsS http://127.0.0.1:18080/readyz
curl -fsS http://127.0.0.1:18080/device
curl -fsS http://127.0.0.1:18080/stats
curl -fsS -H 'Content-Type: application/json' \
  -d '{"prompt":"hello"}' http://127.0.0.1:18080/inference
```

Press Ctrl-C in terminal A to shut down. Omit FAKE_GPU_DEVICES to run without a device identity.

## Container verification

The project Colima Docker daemon must be running. Build and test using explicit project-context scripts:

```sh
make mock-image
make mock-smoke
PLATFORM=linux/amd64 IMAGE_TAG=day4-amd64 make mock-image
```

The multi-stage Dockerfile uses Go 1.27.1 and a scratch runtime, UID/GID 65532:65532, and a static binary. Kubernetes probes are HTTP probes; there is no shell-based HEALTHCHECK. The build context excludes credentials, work evidence and unrelated repository files.

The smoke test verifies the image user, runs a temporary read-only container with no capabilities, uses PORT=9090 and a random loopback host port, calls all endpoints, stops via SIGTERM, checks exit code 0, and removes only the container ID it created. HTTP waits are bounded. Evidence is saved under work/inference-scheduler/placement/day-04. Day 8 adds verified Minikube image loading and operator-driven HTTP/device/rollout proof; see docs/demo.md.

The original project recorded native ARM64 container runtime and AMD64 cross-build checks. Those are historical results. Container builds and runtime for this copy are pending an isolated running cluster/daemon; current evidence is in [progress](inference-scheduler/progress.md).

## Automated checks

```sh
make fmt vet test build envtest check-generated race
go test ./internal/workload/... ./internal/mockinference/...
```

Tests cover device identities, HTTP compatibility, environment/range validation, prompt-byte costs and delays, full/zero queues, FIFO admission, queued and active cancellation, shutdown, coherent snapshots under concurrent load, and promotion/cancellation/shutdown races. Lifecycle checks bind the same wildcard address family as the executable and have deadlines. See the current progress record for actual verification outcomes and the SDK override needed by the inherited full race suite.
