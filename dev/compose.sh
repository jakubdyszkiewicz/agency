#!/bin/sh
set -eu
# Permit the development host and its MagicDNS name in addition to the
# internal Compose service name. Callers can supply additional hostnames.
local_hostname=$(hostname)
tailnet_hostname=""
if command -v tailscale >/dev/null 2>&1 && command -v jq >/dev/null 2>&1; then
  tailnet_hostname=$(tailscale status --self --json 2>/dev/null | jq -r '.Self.DNSName // empty' 2>/dev/null | sed 's/\.$//' || true)
fi
export AGENCY_DEV_PASEO_HOSTNAMES="paseo,${local_hostname}${tailnet_hostname:+,$tailnet_hostname}${AGENCY_DEV_PASEO_HOSTNAMES:+,$AGENCY_DEV_PASEO_HOSTNAMES}"
if [ -s .dev/auth/signing-key ] && [ -s .dev/auth/admin-token ]; then
  AGENCY_DEV_SIGNING_KEY=$(cat .dev/auth/signing-key)
  AGENCY_DEV_ADMIN_TOKEN=$(cat .dev/auth/admin-token)
  export AGENCY_DEV_SIGNING_KEY AGENCY_DEV_ADMIN_TOKEN
fi
AGENCY_DEV_UID=$(id -u)
AGENCY_DEV_GID=$(id -g)
export AGENCY_DEV_UID AGENCY_DEV_GID
export AGENCY_DEV_WORKSPACE="${AGENCY_DEV_WORKSPACE:-$PWD/.dev/workspace}"
export AGENCY_DEV_CODEX_HOME="${CODEX_HOME:-$HOME/.codex}"
export AGENCY_DEV_OPENCODE_DATA="${XDG_DATA_HOME:-$HOME/.local/share}/opencode"
for path in "$AGENCY_DEV_WORKSPACE" "$AGENCY_DEV_CODEX_HOME" "$AGENCY_DEV_OPENCODE_DATA"; do
  case "$path" in
    /*) ;;
    *) printf 'Development paths must be absolute: %s\n' "$path" >&2; exit 1 ;;
  esac
done
if [ "${1:-}" = "up" ]; then
  mkdir -p "$AGENCY_DEV_WORKSPACE" "$AGENCY_DEV_CODEX_HOME" "$AGENCY_DEV_OPENCODE_DATA"
fi
exec docker compose -f compose.dev.yaml "$@"
