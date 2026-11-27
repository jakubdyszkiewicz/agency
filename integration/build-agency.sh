#!/usr/bin/env bash
# Build the static linux agency binary, with the docs site embedded, into $1/agency.
# It runs on the host so it reuses the caller's Go build and module caches,
# which Docker builds cannot use. The integration and UI e2e images copy it.
# Run it from the repository root; it rebuilds incrementally on every call.
set -euo pipefail
out="${1:?usage: build-agency.sh OUTPUT_DIR}"
case "$(docker info --format '{{.Architecture}}')" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "Unsupported Docker architecture" >&2; exit 1 ;;
esac
mkdir -p "$out" integration/.build
# Parallel callers share internal/docsite/dist, so the docs build is serialized.
(
  flock 9
  mise run docs:build >&2
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$out/agency" ./cmd/agency
) 9>integration/.build/.lock
