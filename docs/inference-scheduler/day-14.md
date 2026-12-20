# Day 14 handoff — 21 December 2026

Completed the documentation/handoff checkpoint, emphasizing a standalone macOS deployment README. The [final handoff](final-handoff.md) maps implementation/validation and preserves known limits.

## Documentation changes

- Reorganized README into numbered prerequisites → tool install → native build → cluster → image build/load → Helm deploy → request → policy → load → stop/resume steps.
- Added two colored Mermaid block diagrams separating inference flow from placement/control flow, plus a text fallback and nested Mac/VM/node budget map.
- Listed all six host binaries, four image targets, three chart/release/namespace roles, expected outputs, terminal roles, required forwarding restarts, unique-tag rebuilds, tests, optional archive packaging and ordered cleanup/destruction.
- Preserved the earlier capacity/extra-workload commands and historical user capture in `docs/placement-examples.md`.
- Rewrote architecture/troubleshooting/current toolchain guides, archived prior toolchain notes, and distinguished main gateway demos from inherited placement suites.
- Consolidated measured results, acceptance evidence, original-project provenance, supported platform and follow-up work. No application runtime code changed in this checkpoint.

## README demo replay

Resumed the owned existing three-node cluster, ran `make build helm-test fmt-check`, inherited backend `helm-verify`, and gateway status. Captured the original gateway Helm values, then exercised round_robin → least_queue → weighted using the README's real Service port-forward and curl path. Eight successful inference requests per policy (24 total) confirmed actual policy/backend headers and expected response JSON. Pod UIDs changed with policy changes.

The optional backend forward returned ready simulated `/stats`. The weighted load example completed **60/60 measured requests plus four warmup requests**, with valid identity/policy checks and CSV/JSON artifacts. The original gateway values were restored exactly. Project VM/nodes were stopped again and profiles/data preserved; the unrelated `hsm` profile remained stopped.

Evidence under `work/inference-scheduler/day-14/`: `doctor.log`, `cluster-up.log`, `demo.log`, `demo-commands.log`, `readme-demo-result.json`, `gateway-original-values.json`, `backend-stats.json` and `load/{requests.csv,warmup.csv,summary.json}`. The replay helper is retained there as an ignored audit artifact, not another product entry point.

The replay used the existing owned installation/images, not a fresh Mac or empty-cluster provisioning. Day 13 independently built/loaded/executed current container targets. Dependency installation and permanent destruction commands are documented but were not rerun against working host tools/data. Homebrew bootstrap/PATH instructions were checked against its official installation documentation.

## Final verification

`SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` passed, exit 0: format/vet, Go tests, six native builds, generated-file checks, three-chart Helm checks, shell/image/integration guards, temporary API-server tests and all internal-package race checks. Existing SDK workaround linker warnings remain without failures. Log: `work/inference-scheduler/day-14/checks.log`.

The changed documentation's local links/anchors, README shell-block syntax and Make target references were checked. Two Mermaid sources and a text fallback are present; no Mermaid renderer was invoked. Native build/chart/demo commands passed; prerequisite installation and destructive cleanup snippets were syntax/source checked rather than executed. Source-preservation and final artifact checks are retained under `work/inference-scheduler/day-14/`.

## Exact changed paths

- `README.md`: complete Mac walkthrough, diagrams and commands.
- `docs/architecture.md`, `docs/troubleshooting.md`, `docs/toolchain.md`: current component/operational/toolchain guidance.
- `docs/placement-examples.md`, `docs/toolchain-history.md`: preserved optional examples/historical notes.
- `docs/demo.md`, `docs/local-cluster.md`, `docs/helm.md`: clarified current entry points and chart/cleanup scope.
- `docs/inference-scheduler/{implementation-plan,progress,changed-files}.md`: completed milestone status/inventory.
- `docs/inference-scheduler/final-handoff.md`, `docs/inference-scheduler/day-14.md`: final acceptance, evidence, limits and this record.

Original source-project hashes and a before/after inventory are retained with Day 14 evidence. No publication, commit, destructive cluster deletion or unrelated cluster operation is part of this checkpoint.
