# Implementation progress — updated 13 December 2026

Days 1–9 are implemented with local verification. [Plan](implementation-plan.md), [design contract](design.md), [repository audit](audit.md), and [exact changed-file inventory](changed-files.md). Days are milestones, not elapsed calendar days. The gateway includes all routing policies, a built Linux ARM64 image archive, a Dockerfile target and a standalone Helm chart. Local Helm install/desired-state upgrades/uninstall passed; image runtime/import and live pod rollouts remain pending. Failure acceptance, the load tool and comparative results remain later milestones.

## Day 1 — Audit, baseline and isolation

Inspected both projects and applicable instructions. Confirmed the copy matched the original except two missing hidden ignore files. Restored ignores; retained the existing Go module, API group and chart directories. Updated active profile/context checks, release/image names, ownership labels, manifests, script fixtures and command docs for isolated `gpu-aware-inference-scheduler` use. Moved operational evidence paths to `work/inference-scheduler/` and kept the old marker/evidence intact. Added `make verify-local`; live `verify` tolerates this copy's lack of Git. No Git initialization or cluster mutation.

Exact file groups: [environment and packaging isolation](changed-files.md#environment-and-packaging-isolation), [documentation](changed-files.md#documentation), plus Makefile and restored ignores. The inventory includes every path rather than hiding identity changes behind directory names.

Commands and outcomes:

- `diff -qr -x .git -x .DS_Store <original> <copy>` before edits: only `.dockerignore` and `.gitignore` missing.
- `git status --short` / `git rev-parse --show-toplevel`: expected failure, no Git repository.
- `kubectl config get-contexts`, `colima list --json`, `minikube profile list -o json`: only unrelated `hsm`; Colima stopped; Minikube could not inspect runtime through an unavailable default Docker socket. Neither project profile existed.
- `make fmt-check vet test build check-generated helm-test shell-test`: baseline passed after approved Go-cache access retry. Log: `work/inference-scheduler/day-01/baseline.log`.
- `make envtest race`: baseline envtest passed; controller race link failed with default macOS SDK. Log: `baseline-envtest-race.log`. Final workaround results below supersede this failure.
- `make doctor`: passed, no installations. Log: `tools.log`.
- Original-project SHA-256 comparison: 127 source/config/document files unchanged; no command ran with original project as working directory. Evidence: `original-source-sha256.json`, `preservation.txt`.

Risks: isolated cluster provisioning/lifecycle has not run. Profile identity tests prove the guards, not a new cluster's behavior. Next: freeze backend/routing semantics before application code.

## Day 2 — API and policy design

Created `docs/inference-scheduler/implementation-plan.md` and `design.md`: request-byte work units; bounded admission; startup/API/chart bounds; coherent stats and latency units; simulated GPU occupancy; direct pod discovery; stale-state and timeout behavior; conservative assignment accounting; round-robin/least-queue/weighted formulas; single-replica rollout semantics; repeatable measurement requirements.

Check: reviewed the contracts against actual HTTP handlers, operator-owned environment replacement, UID selectors, named Service ports, CRD generation and chart schema conventions. No measurements claimed. Policy and discovery sections are explicitly marked planned.

Risks: conservative stats/reservation accounting may temporarily double-count in-flight work; implement concurrency tests with the gateway. Weighted formula still needs policy tests and benchmark evaluation. Next: implement backend simulation through the existing mock and typed AIWorkload configuration.

## Day 3 — Bounded backend simulation

Added shared `internal/simulation/config.go`; backend configuration/strict prompt decoding and byte-cost logic in `internal/mockinference/config.go` and `request.go`; extended `server.go`, `state.go` and `cmd/mock-inference/main.go`. Simulation uses cancelable timers, bounded processing slots and a bounded FIFO, returning 429/Retry-After on overload. Explicit zero queue/delay settings work. Shutdown rejects waiting work and drains active work.

Added optional typed `spec.simulation` in `api/v1alpha1/aiworkload_types.go`; workload builders inject validated settings only when requested. Regenerated deepcopy and CRD, synchronized the platform chart CRD; AIWorkload values/template/schema support configuration and `simulation: null`. Updated both relevant Docker builder contexts and `.dockerignore` for the shared package. Exact paths: [backend/API implementation](changed-files.md#backendapi-implementation) and [tests](changed-files.md#tests).

Commands: `make fmt generate helm-sync` (generation needed approved cache access), focused `go test ./internal/mockinference ./internal/workload ./api/v1alpha1` (passed), then full final verification below. API-server tests verify admission bounds, environment translation, template generation changes, drift repair and removal of simulation configuration. No live Deployment rollout claimed.

Risks: request-size work units and delays model CPU-only mock work; they say nothing about token counts, GPU speed or real model service time. Dockerfile contexts are updated but actual container builds/runtime are pending. Next: expose/test coherent stats and concurrent transitions.

## Day 4 — Stats and concurrency verification

GET /stats reports ready/simulation/device identity, active/queued requests and work, capacities, configured delay coefficients, completed/canceled/rejected counters, cumulative successful admission-to-completion mean latency in milliseconds, and explicitly simulated GPU busy percentage. State transitions/snapshots use one mutex. No worker goroutine is created per queued job. Existing inference success JSON is preserved.

Exact paths: `internal/mockinference/state.go`, `server.go`, `simulation_test.go`; `internal/workload/simulation_test.go`; API deepcopy, Helm and envtest test extensions; `docs/mock-inference.md`, `docs/api.md`, `docs/helm.md`, `docs/inference-scheduler/design.md`. The shared inventory lists all API/packaging dependencies.

Final command: `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` — **passed, exit 0**. This ran format checks, vet, all Go tests, native builds, generation reproducibility, strict Helm lint/render/schema checks, shell syntax/ownership/context guards, actual local API-server admission/reconciliation/status tests, and all internal-package race tests. Evidence: `work/inference-scheduler/day-01/checks.log`. The SDK workaround produced linker warnings about newer-macOS objects, but all tests and race checks passed. Documentation-only edits followed this verification; application/test code did not change.

Backend tests cover byte costs, configured delay, invalid/boundary startup settings, configured prompt limits, saturation without readiness flapping, zero/full FIFO queues, FIFO service, active/queued cancellation, slot recovery, shutdown and simultaneous promotion/cancellation/shutdown. A concurrent 128-request test checks snapshot invariants and exact response/counter accounting. These are correctness checks, not comparative routing benchmarks.

Risks/blockers: no remaining local test failure. The new isolated cluster is absent; live profile lifecycle, container runtime, scheduling and Helm upgrades are unverified. No gateway or benchmark exists yet. Next is Day 5: add bounded EndpointSlice discovery for one backend Service and direct per-pod request forwarding, then implement policies in Days 6–8.

## Day 5 — Gateway discovery and forwarding

Completed 10 December 2026. Added the separate gateway entry point and discovery/HTTP/lifecycle implementation under `cmd/inference-gateway/` and `internal/gateway/`. The gateway lists only the backend Service's ready Pod endpoints, handles membership/replacement/dual-stack addresses, expires stale discovery, and forwards directly to pod IPs. Temporary `discovery_first` selection exercises the forwarding path; round robin and backend stats polling remain Day 6 work. Bounded admission and basic network/shutdown safeguards were implemented now so the application has bounded upstream work.

Focused gateway tests and `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` passed, including native gateway build, existing API/Helm/shell checks and gateway race checks. IPv6 forwarding passed on this host. Evidence: `work/inference-scheduler/day-05/`. Exact files, commands, outcomes, risks and next work are in the [Day 5 handoff](day-05.md); configuration is in the [gateway guide](../inference-gateway.md).

No live cluster validation or mutation occurred. Gateway image/Helm/pod deployment remains Day 9 and real cluster acceptance remains Day 13. Next: stable round-robin selection and fresh-backend-stats eligibility, while preserving bounded admission and direct forwarding.

## Day 6 — Round robin and fresh backend eligibility

Completed 10 December 2026. Replaced the bootstrap selector with stable concurrent round robin, direct bounded /stats polling, one-second sample expiry, validation of backend work/capacity fields and common eligibility checks. Added aggregate conservative reservations now so simultaneous selections cannot all reuse cached free capacity; least-queue ranking remains Day 7. Readiness requires fresh ready backend observations, while the existing 128-request global bound remains in effect.

Focused tests and the full SDK-overridden `make verify-local` passed, including concurrent membership/selection and gateway race checks. A local 72-request HTTP correctness test returned exactly 24 responses from each of three mock backends, with matching backend/policy headers. These are correctness results, not routing benchmarks or real GPU measurements. Built CLI startup validation passed; no cluster access or mutation occurred. Exact files, commands/outcomes, conservative-accounting limitations and next work are in the [Day 6 handoff](day-06.md). Current behavior/configuration is in the [gateway guide](../inference-gateway.md); evidence is under `work/inference-scheduler/day-06/`.

Next: Day 7 least-queue ranking with rotating ties, using the common eligibility/reservation state already implemented. Gateway image/Helm deployment still follows on Day 9; live Kubernetes validation remains pending.

## Day 7 — Least-queue routing

Completed 10 December 2026. Added `--policy=least_queue`, choosing the eligible backend with minimum active + queued + locally unacknowledged requests and rotating equal-score ties. The score and reservation update use the same lock. Round robin remains the default; both policies reuse the existing stats/freshness/admission and completion accounting.

Focused gateway tests and the full SDK-overridden `make verify-local` passed, including shared reservation/membership suites under both policies and race checks. Tests verified lower observed load, rotation after stats refresh, concurrent scores/reservations, stale/unready/full/size filtering, real mock /stats/forwarding, cancellation/failure cleanup and startup validation. A 240-assignment correctness test with six preexisting requests on one backend allocated 76/82/82 new requests, equalizing estimated totals. This is not a performance benchmark.

Exact paths, commands/outcomes, limitations and next work are in the [Day 7 handoff](day-07.md). Evidence: `work/inference-scheduler/day-07/`. No cluster changes occurred and the original project is preserved. Least queue counts requests equally regardless of prompt work size; weighted routing on Day 8 adds explicit work/capacity-based preference. Gateway image/Helm deployment remains Day 9 and live Kubernetes validation remains pending.

## Day 8 — Dynamic weighted routing

Completed 12 December 2026. Added `--policy=weighted`, choosing probabilistically from eligible backends with `W = C / (T * (1 + O/(C*u)))`: concurrent capacity C, request-size service estimate T (minimum 1 ms), incoming work units u and active + queued + locally unacknowledged work O. Weights and random selection use the existing reservation lock. Round robin remains the default; all three routing policies are now implemented. No new GPU telemetry, dependency or tuning flag was introduced.

Focused tests and the full SDK-overridden `make verify-local` passed, including native builds, existing API/Helm/shell checks and all-policy reservation/membership race checks. Seeded correctness tests verified capacity/service/load/request-size effects, numerical bounds, local pending-work penalties and stable results across endpoint order; real mock HTTP forwarding preserved backend identity and the weighted policy header. Built CLI validation passed. Exact test outcomes, file paths and commands are in the [Day 8 handoff](day-08.md); evidence is under `work/inference-scheduler/day-08/`. No comparative performance result or live Kubernetes deployment is claimed.

The original source project remains unchanged and no cluster resources were modified. Next: Day 9 gateway image and Helm packaging, including policy validation/upgrade behavior and one-replica ownership/security conventions. Repeated comparative measurements remain Day 12 and live integration Day 13.

## Day 9 — Gateway image and Helm packaging

Completed the local packaging checkpoint on 13 December 2026. Built a 25,446,400-byte Linux ARM64 OCI image archive tagged `gpu-aware-inference-scheduler/inference-gateway:dev`, verified its static ELF/config/layer/digests, and packaged `inference-gateway-0.1.0.tgz`. Added a Dockerfile target, a daemonless image builder and guarded import/load integration. The separate chart owns only gateway Deployment/Service/service account/namespace-scoped listing permissions. It enforces one replica/Recreate and validates policies through both schema and template guards; policy arguments and image ID are part of the pod template.

Final `make verify-local` with the established SDK override passed, including image-format tests, three-chart contracts/invalid values, shell guards, existing Go/API/race checks and real Helm desired-state upgrades against a temporary local API server. That test exercised install, all policy updates and uninstall while preserving a backend Service. Exact paths/artifact IDs, commands and outcomes are in the [Day 9 handoff](day-09.md); evidence, built image, packaged chart and reviewable values/manifests are under `work/inference-scheduler/day-09/`.

No Docker daemon or project cluster was running, so the image was created as a local OCI/Docker-compatible archive without starting a VM/cluster. Container import/execution and live pod rollouts remain unverified. No registry push, cluster mutation or original-project edit occurred. Next is Day 10's failure-handling acceptance; live integrated validation remains Day 13.

## Day 10 — Failure-handling acceptance

Added on 15 December 2026: 81 new failure acceptance scenarios in nine test groups across round robin, least queue and weighted routing. They use actual loopback stats/inference HTTP, the real mock backend for overload/cancellation, fake Kubernetes EndpointSlice transitions and controlled clocks for exact expiry boundaries. Coverage includes backend errors/no POST retries, timeout and broken/oversized responses, stale/invalid/unready stats, degraded-pool routing, endpoint removal/replacement during dispatch, independent discovery expiry, cancellation/capacity recovery, shutdown/drain and bounded stats worker exit. Runtime routing defaults and application code are unchanged; the existing safeguards passed these scenarios.

`make gateway-failure-test` passed all nine groups/81 scenarios, and the full SDK-overridden `make verify-local` passed, including Go/API/Helm/image/shell regression and all internal-package race checks. Existing SDK linker warnings remain without test/race failures. The [Day 10 handoff](day-10.md) records the failure matrix, current limits, exact changes and command outcomes. Current logs and source-preservation evidence are under `work/inference-scheduler/day-10/`.

The user reports completing the earlier manual image/deployment/routing test steps. This checkpoint makes no additional live Kubernetes failure or performance claim and does not mutate cluster resources. Next: Day 11's bounded load generator and per-attempt CSV/latency/error/backend summaries; comparative measurement remains Day 12 and automated live integration Day 13.

## Day 11 — Bounded load client and result summaries

Implemented on 16 December 2026: `cmd/inference-load` / `internal/inferenceload` and `make load-build load-test`. The fixed-worker client generates deterministic prompt-size plans, streams measured and warmup CSV separately, and saves JSON settings, workload/artifact hashes, actual wall-time attempted/successful throughput, all-attempt/success-only nearest-rank p50/p95, errors and backend counts. It preserves failures/cancellations and distinguishes untouched work. Expected policy/backend/JSON contract checks reject mislabeled runs; comparison guards reject incompatible workload/settings/environment/backend evidence. Existing results are never overwritten.

Focused library/CLI checks and the full SDK-overridden `make verify-local` passed, including the fifth executable build, inherited API/Helm/shell/image checks and all internal-package race checks. Existing SDK linker warnings remain without test/race failures. Three retained local smoke runs exercised actual round_robin, least_queue and weighted gateways with two actual mock HTTP backends: each produced 12 successful attempts and 12 measured CSV rows with valid identity headers. These short correctness runs do not establish comparative performance. See [Day 11 handoff](day-11.md), [usage/metrics](../inference-load.md) and `work/inference-scheduler/day-11/` for exact evidence.

The original project remains unchanged and this checkpoint made no cluster mutations. Next: Day 12 repeated balanced/unequal-capacity/failure-overload comparisons with matching settings and raw evidence; automated live Kubernetes integration remains Day 13.

## Day 12 — Repeated local policy comparisons

Implemented on 17 December 2026: `cmd/inference-bench` / `internal/inferencebench`, fresh local gateway/mock fixtures, four controlled scenarios, rotated policy order and three repetitions per policy/scenario. Added load-client pacing, UTC request timestamps, an experiment measurement anchor and rate-aware comparisons. Retained canonical settings, workload/CSV hashes, per-run backend identities and planned/actual failure events. Raw artifacts are re-read and validated before aggregating throughput, latency, errors, backend distribution and recovery; reports include sample standard deviation and ranges.

The default suite completed all 36 runs (8,640 measured plus 432 warmup attempts), exit 0, in approximately 164 seconds. Balanced throughput was about 57.5 successful requests/s for every policy. In the unequal fixture, weighted achieved 72.55/s versus 65.42/s least queue and 59.39/s round robin, with zero observed errors; weighted also had greater run-to-run throughput variation. Overload results were essentially equal with 95.83% errors. Failure results favored least queue slightly for successful throughput/error rate; weighted had higher success p95. All nine failure runs demonstrated healthy continuity and replacement recovery. See [Day 12 handoff](day-12.md) for the full table, interpretation and limitations; raw evidence is under `work/inference-scheduler/day-12/benchmark/`.

Focused checks and the full SDK-overridden `make verify-local` passed, including all six native builds, inherited API/Helm/shell/image checks and all internal-package race checks. Existing SDK linker warnings remain without failures. Full verification ran after the benchmark to avoid competing with its measurements. The original source project remains unchanged and no cluster commands were run. Next: Day 13 isolated Kubernetes integration with real EndpointSlice churn, policy upgrades and live evidence.

## Day 13 — Live Kubernetes acceptance

Completed on 18 December 2026 in the owned three-node Kubernetes v1.37.0/containerd ARM64 cluster. Built/loaded unique `day13` images, deployed two operator-owned heterogeneous backends and a separate gateway in a fresh namespace, and passed 36 measured requests per policy. Headers recorded real pod UIDs/sockets; Helm policy changes produced new gateway UIDs. Round robin assigned 18/18, least queue 21/15 and weighted 31/5 across fast/slow pods. This is functional evidence, not a repeated live performance comparison.

Passed live discovery authorization outage/expiry/recovery (4.68 seconds observed), namespace RBAC isolation, backend deletion/EndpointSlice replacement, bounded overload (24 × 503), queued-request deadlines (200/200/504/504), client cancellation/capacity recovery, and active-request SIGTERM drain followed by kubelet container restart. Added a repeatable guarded harness, local cleanup/membership tests, API proxy URL support and gateway drain logs. Also fixed inherited Helm verification incorrectly counting terminal pod history; the original sample then passed live verification without deleting historical pods.

The first attempt exposed a no-op Helm rollout assertion in the harness; it was corrected and its failure/cleanup evidence retained. The complete second run and cleanup passed. Original platform values/device count were restored and the project VM/nodes stopped to match their starting state. Full SDK-overridden `make verify-local` passed, including integration guards, inherited API/Helm/shell/image checks and all internal-package race checks. The original source project remains unchanged. See [Day 13 handoff](day-13.md), [repeatable workflow](../gateway-integration.md), and `work/inference-scheduler/day-13/`.

Next: Day 14 final architecture/demo/troubleshooting and measured-results handoff, preserving the explicit limits around simulated inference, API-proxied traffic, test-managed pool labels and untested node/network failures.

## Day 14 — Clear Mac walkthrough and final handoff

Completed the documentation rewrite on 21 December 2026: numbered README steps include Command Line Tools/Homebrew, missing-tool installation, six native builds, four Linux image builds/load, three-chart deployment, gateway forwarding/curl, all policies, load/benchmarks, unique-tag rebuilds, verification, restart and ordered cleanup. Added colored request/deployment Mermaid block diagrams plus a text fallback/topology map. Preserved optional placement/user-capacity captures and older toolchain notes in separate guides; refreshed architecture/troubleshooting/current toolchain and added the [final handoff](final-handoff.md).

The owned existing cluster was resumed for a README replay. Native builds/chart checks and inherited backend verification passed; real Service port-forward/curl confirmed eight successful requests per policy (24 total), with new pod UIDs on policy changes. Optional backend stats inspection passed. The documented weighted load example completed 60/60 measured requests plus four warmup requests with valid headers/artifacts. Original gateway Helm values were restored exactly and project nodes/VM were stopped again; profiles/data remain. This replay did not install host prerequisites from scratch or destroy cluster data.

Final SDK-overridden `make verify-local` passed, including six native builds, inherited API/Helm/shell/image checks and all internal-package race checks. Documentation links/anchors, README shell syntax/Make targets and replay artifacts were checked; SDK workaround warnings remain without failures. The [Day 14 handoff](day-14.md) records scope/evidence and the [final handoff](final-handoff.md) is the entry point for acceptance and remaining limits. No runtime code, original source-project edit, commit or publication is part of this checkpoint. All fourteen milestones are complete within the stated simulated-inference/native-ARM64 scope.
