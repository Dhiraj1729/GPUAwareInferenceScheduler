#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/lib/environment.sh"
topology
out="${GATEWAY_EVIDENCE_ROOT:-$ROOT/work/inference-scheduler/day-13/live-$(date -u +%Y%m%dT%H%M%SZ)-$$}"
python3 "$ROOT/tests/integration/gateway_live.py" --output "$out"
