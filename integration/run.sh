#!/usr/bin/env bash
set -euo pipefail

# A distinct Compose project and image per invocation allow concurrent runs
# without ever attaching to the developer's Compose environment.
run_dir="$(mktemp -d "${TMPDIR:-/tmp}/agency-integration-XXXXXXXXXX")"
run_name="$(basename "$run_dir" | tr '[:upper:]' '[:lower:]')"
# Build agency here on every run, so the stack always tests the current code.
repo_root="$(pwd)"
bin_dir="$repo_root/integration/.build/$run_name"
./integration/build-agency.sh "$bin_dir"
export AGENCY_INTEGRATION_BIN_DIR="$bin_dir"
export AGENCY_INTEGRATION_BINARY="integration/.build/$run_name/agency"
export AGENCY_INTEGRATION_SIGNING_KEY="$(openssl rand -hex 32)"
export AGENCY_INTEGRATION_TOKEN="$(AGENCY_SIGNING_KEY="$AGENCY_INTEGRATION_SIGNING_KEY" mise run run -- token issue --name integration)"
export AGENCY_INTEGRATION_IMAGE="agency-integration:${run_name}"
export AGENCY_INTEGRATION_AGENCY_IMAGE="agency-integration-server:${run_name}"
compose=(docker compose -p "$run_name" -f integration/compose.yaml)

cleanup() {
  local status=$? cleanup_status=0
  trap - EXIT
  set +e
  "${compose[@]}" down --volumes --remove-orphans || cleanup_status=1
  if docker image inspect "$AGENCY_INTEGRATION_IMAGE" >/dev/null 2>&1; then
    docker image rm "$AGENCY_INTEGRATION_IMAGE" || cleanup_status=1
  fi
  if docker image inspect "$AGENCY_INTEGRATION_AGENCY_IMAGE" >/dev/null 2>&1; then
    docker image rm "$AGENCY_INTEGRATION_AGENCY_IMAGE" || cleanup_status=1
  fi
  rm -rf "$bin_dir"
  rmdir "$run_dir" || cleanup_status=1
  if [ "$status" -eq 0 ] && [ "$cleanup_status" -ne 0 ]; then status=1; fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

"${compose[@]}" up -d --build --wait
export AGENCY_INTEGRATION_CONTAINER_ID="$("${compose[@]}" ps -q paseo)"
if [ -z "$AGENCY_INTEGRATION_CONTAINER_ID" ]; then
  echo 'Compose did not return a Paseo container ID' >&2
  exit 1
fi
container_name="$(docker inspect --format '{{.Name}}' "$AGENCY_INTEGRATION_CONTAINER_ID")"
export AGENCY_INTEGRATION_CONTAINER="${container_name#/}"
if [ -z "$AGENCY_INTEGRATION_CONTAINER" ]; then
  echo 'Docker did not return a Paseo container name' >&2
  exit 1
fi
export AGENCY_INTEGRATION_AGENCY_CONTAINER_ID="$("${compose[@]}" ps -q agency)"
if [ -z "$AGENCY_INTEGRATION_AGENCY_CONTAINER_ID" ]; then
  echo 'Compose did not return an Agency container ID' >&2
  exit 1
fi
agency_container_name="$(docker inspect --format '{{.Name}}' "$AGENCY_INTEGRATION_AGENCY_CONTAINER_ID")"
export AGENCY_INTEGRATION_AGENCY_CONTAINER="${agency_container_name#/}"
# Specs inspect and prepare the shared daemon directly, without the paseo CLI.
export AGENCY_INTEGRATION_PASEO_ENDPOINT="$("${compose[@]}" port paseo 6767)"
if [ -z "$AGENCY_INTEGRATION_PASEO_ENDPOINT" ]; then
  echo 'Compose did not publish the Paseo daemon port' >&2
  exit 1
fi
# Specs run in parallel against the shared stack, one Ginkgo process per CPU
# Docker can use; specs mostly wait on the stack, so this keeps it busy without
# saturating it. AGENCY_INTEGRATION_PROCS overrides the count.
procs="${AGENCY_INTEGRATION_PROCS:-}"
if [ -z "$procs" ]; then
  procs="$(docker info --format '{{.NCPU}}' 2>/dev/null || true)"
  case "$procs" in '' | *[!0-9]*) procs=4 ;; esac
  if [ "$procs" -lt 2 ]; then procs=2; fi
fi
# GINKGO_FLAGS is intentionally split into arguments, as in the original task.
# Arguments of the script (Ginkgo flags such as --focus) go before the package.
# shellcheck disable=SC2086
ginkgo -p --procs="$procs" --tags=integration ${GINKGO_FLAGS:-} "$@" ./integration
