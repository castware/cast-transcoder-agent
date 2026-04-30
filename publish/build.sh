#!/usr/bin/env bash
# Linux amd64 정적 바이너리 빌드 스크립트
# 출력: publish/install/transcoding-agent

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

OUTPUT="publish/install/transcoding-agent"
mkdir -p "$(dirname "$OUTPUT")"

GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
    go build -trimpath -ldflags="-s -w" \
    -o "$OUTPUT" \
    ./cmd/agent

echo "built: $OUTPUT"
ls -la "$OUTPUT"
