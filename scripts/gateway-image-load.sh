#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/lib/environment.sh"
topology
arch="$(k get node "$GPU_NODE" -o jsonpath='{.status.nodeInfo.architecture}')"
case "$arch" in arm64|amd64) ;; *) fail 'Unsupported cluster architecture.' ;; esac
base="$ROOT/work/inference-scheduler/day-09/images/inference-gateway-linux-$arch"
[[ -f "$base.tar" && -f "$base.json" ]] || fail 'Run make gateway-image for the cluster architecture first.'
image="gpu-aware-inference-scheduler/inference-gateway:${IMAGE_TAG:-dev}"
jq -e --arg image "$image" --arg platform "linux/$arch" '.image==$image and .platform==$platform' "$base.json" >/dev/null || fail 'Archive image tag/platform mismatch.'
actual="sha256:$(shasum -a 256 "$base.tar" | awk '{print $1}')"
[[ "$actual" == "$(jq -er .archive_sha256 "$base.json")" ]] || fail 'Archive checksum mismatch.'
docker --context "$DOCKER_CONTEXT" load --input "$base.tar"
docker --context "$DOCKER_CONTEXT" image inspect "$image" >/dev/null || fail 'Imported image tag is not resolvable. Rebuild the archive with make gateway-image, then retry make gateway-image-load.'
COMPONENTS=inference-gateway bash "$ROOT/scripts/images.sh" load
