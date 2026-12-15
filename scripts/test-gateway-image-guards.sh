#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
for script in gateway-image-load.sh images.sh; do
  for context in unrelated hsm gpu-node-selector; do
    output="$(KUBE_CONTEXT="$context" bash "$root/scripts/$script" load 2>&1)" && { echo 'FAIL: image import accepted a foreign context'; exit 1; }
    [[ "$output" == *'Unexpected context; refusing operation.'* ]] || { echo "$output"; exit 1; }
  done
done
echo 'PASS: image import/load entry points reject foreign contexts before mutation.'
