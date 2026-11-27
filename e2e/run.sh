#!/usr/bin/env bash
set -euo pipefail

# Real-agent E2E tests. They call a paid model and are not deterministic, so
# they run only on demand: mise run e2e [-- ginkgo args]. Each spec starts its
# own Agency server and Paseo daemon; this script builds the image they share.

model="${AGENCY_E2E_MODEL:-opencode-go/glm-5.3-flash}"

# Use OPENCODE_API_KEY if set, else the host's OpenCode Go login. Only the key
# leaves the host; other credentials in auth.json stay there.
api_key="${OPENCODE_API_KEY:-}"
if [ -z "$api_key" ]; then
  auth="${XDG_DATA_HOME:-$HOME/.local/share}/opencode/auth.json"
  if [ -r "$auth" ]; then
    api_key="$(jq -r '."opencode-go".key // empty' "$auth")"
  fi
fi
if [ -z "$api_key" ]; then
  echo 'No OpenCode Go credentials: run "opencode auth login" and choose OpenCode Go, or set OPENCODE_API_KEY.' >&2
  exit 1
fi

run_dir="$(mktemp -d "${TMPDIR:-/tmp}/agency-e2e-XXXXXXXXXX")"
run_name="$(basename "$run_dir" | tr '[:upper:]' '[:lower:]')"
base_image="agency-e2e-base:${run_name}"
image="agency-e2e:${run_name}"
artifacts="${AGENCY_E2E_ARTIFACTS:-$PWD/.e2e/$(date +%Y%m%d-%H%M%S)}"

cleanup() {
  local status=$?
  trap - EXIT
  set +e
  docker image rm "$image" "$base_image" >/dev/null 2>&1
  rmdir "$run_dir"
  echo "E2E artifacts: $artifacts"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Compose always builds with BuildKit, which the base image's cache mounts need;
# plain docker build falls back to the legacy builder when buildx is missing.
# The other variables only satisfy the compose file and are not used.
AGENCY_INTEGRATION_IMAGE="$base_image" AGENCY_INTEGRATION_AGENCY_IMAGE=unused AGENCY_INTEGRATION_TOKEN=unused AGENCY_INTEGRATION_SIGNING_KEY=unused \
  docker compose -p "$run_name" -f integration/compose.yaml build --quiet paseo >/dev/null
docker build -q -f e2e/Dockerfile --build-arg BASE_IMAGE="$base_image" -t "$image" e2e >/dev/null

mkdir -p "$artifacts"
signing_key="$(openssl rand -hex 32)"
token="$(AGENCY_SIGNING_KEY="$signing_key" mise run run -- token issue --name e2e)"
export AGENCY_E2E_IMAGE="$image" AGENCY_E2E_MODEL="$model" AGENCY_E2E_ARTIFACTS="$artifacts" \
  AGENCY_E2E_SIGNING_KEY="$signing_key" AGENCY_E2E_TOKEN="$token" AGENCY_E2E_OPENCODE_API_KEY="$api_key"
echo "Running real-agent E2E tests with $model"
# shellcheck disable=SC2086
ginkgo -p --procs="${AGENCY_E2E_PROCS:-3}" --timeout="${AGENCY_E2E_SUITE_TIMEOUT:-1h}" --tags=e2e ${GINKGO_FLAGS:-} "$@" ./e2e
