#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
for context in hsm gpu-node-selector unrelated; do
  if output="$(KUBE_CONTEXT="$context" bash "$root/scripts/gateway-integration.sh" 2>&1)"; then
    echo 'FAIL: integration entry point accepted a foreign context'; exit 1
  fi
  [[ "$output" == *'Unexpected context; refusing operation.'* ]] || { echo "$output"; exit 1; }
done
echo 'PASS: live gateway integration rejects foreign contexts before cluster mutation.'
