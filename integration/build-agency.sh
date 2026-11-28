#!/usr/bin/env bash
# Build the static linux agency binary, into $1/agency.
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
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$out/agency" ./cmd/agency
# The shared Dockerfile.prebuilt copies <os>/<arch>/agency, as GoReleaser lays it out.
mkdir -p "$out/linux/$arch"
cp "$out/agency" "$out/linux/$arch/agency"
