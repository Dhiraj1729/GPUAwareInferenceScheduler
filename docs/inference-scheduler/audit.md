# Repository and environment audit — 9 December 2026

## Source and instructions

Inspected `/Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler` and compared it with the read-only source `/Users/dhirajsriharsha/Preparation/GpuNodeSelector`. No applicable ancestor/project AGENTS.md was found. Before editing, `diff -qr -x .git -x .DS_Store` found only the omitted `.dockerignore` and `.gitignore`; all copied source, binaries and work artifacts matched. Restored both ignore files. The target has no `.git` directory and is not inside a parent Git repository. No Git initialization, commit, remote or publication was performed.

The copied planning approvals and execution results describe the original project; the current user instruction authorizes this project's audit, plan and implementation start. Added links distinguishing historical planning from the current [implementation plan](implementation-plan.md).

Original source preservation: before application edits, saved a SHA-256 manifest of 127 original source/config/document files, excluding `.git`, `bin`, `work` and `.DS_Store`. Compared again after implementation; all 127 remained unchanged. No command was run with the original project as its working directory. Current manifests and preservation result are under `work/inference-scheduler/day-01/`.

## Existing integration points

- `internal/controller`: AIWorkload reconciliation owns Deployment/Service state, enforces owner UID, repairs drift and writes generation-aware status. Keep placement/status logic.
- `internal/workload/builders.go`: UID-derived selectors and Service `http` port; deployment injects PORT only in the baseline. Added optional validated simulation settings here, preserving omission for arbitrary inference images.
- `internal/mockinference/server.go`: baseline standard-library HTTP server with strict POST /inference, device identity, health/readiness and bounded shutdown; no work delay, queue or stats. Extended this implementation.
- `internal/fakegpu`: real device-plugin protocol with fake device IDs, no hardware telemetry. Its allocation/runtime logic is unchanged.
- `charts/gpu-node-selector`: platform CRD/operator/plugin. `charts/aiworkloads`: CR only; operator owns children. Preserve chart directories, API group and Go module `github.com/Dhiraj1729/GpuNodeSelector`.
- `deploy/docker/Dockerfile`: static non-root mock/operator images and root device plugin for kubelet socket access. Shared simulation settings are copied into mock and operator builders and allowed by `.dockerignore`.
- `Makefile`: Go/unit/build/generation, Helm/shell guards, envtest/race and live E2E targets. The inherited verify target mixes local and live operations and assumed Git. Added verify-local and made the optional Git whitespace check tolerate this copy's absence of Git.

## Profiles and ownership

Read-only inventory showed current Kubernetes context `hsm`, a stopped Colima `hsm` VM, and a retained Minikube `hsm` profile. Minikube profile status inspection reported no Docker daemon at the default socket. Neither the original `gpu-node-selector` nor new `gpu-aware-inference-scheduler` profile/context was present. Do not infer that a usable cluster exists from a retained profile configuration.

The copied `work/day-02/managed-environment` points to the original source folder. All active scripts previously targeted `gpu-node-selector`; many manifests, image names and README commands did too. Active scripts now require the isolated profile/context `gpu-aware-inference-scheduler` and Docker context `colima-gpu-aware-inference-scheduler`; images/ownership labels and the platform release use the new prefix. Guard tests reject `gpu-node-selector`, `hsm` and arbitrary contexts before mutation. Old profile names remain only where intentional (chart directory/name, module imports, fake-plugin socket names, rejection tests and historical records).

New creation marker: `work/inference-scheduler/environment/managed-environment`. It is absent until guarded cluster creation actually occurs. Never rewrite the copied old marker to claim a profile. Existing operational evidence paths were moved under `work/inference-scheduler/placement/` so future runs cannot overwrite copied Day 1–10 evidence. No cluster start, apply, install, upgrade, delete or node mutation ran in this checkpoint. Local envtest API servers are temporary test processes, independent of kubeconfig.

## Toolchain and checks

`make doctor` passed: Go 1.27.1 darwin/arm64, Colima 0.10.3, Docker client 29.8.0, Minikube 1.39.0, kubectl 1.37.0 and installed Helm/generators/envtest assets. The module remains Go 1.26.0 with aligned Kubernetes libraries 0.37.0, controller-runtime 0.25.0, controller-gen 0.22.0 and envtest 1.37.0. Exact tool output is saved in `work/inference-scheduler/day-01/tools.log`. No dependency or host-tool installations were needed.

Baseline `make fmt-check vet test build check-generated helm-test shell-test` passed. Sandbox access to the existing Go cache failed initially; the approved retry passed. Baseline envtest passed admission/reconciliation/status suites. Default-SDK race linking failed for the controller on MacOSX27.0 SDK; other internal packages passed. Final `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` passed all local checks, including the updated API and full race suite. The linker emitted newer-macOS object warnings with this workaround; no race/check failure remained.

These results do not validate the new profile lifecycle, container image builds/runtime, Kubernetes scheduling, gateway discovery/forwarding, Helm policy upgrades or comparative performance. Those remain explicit later milestones.
