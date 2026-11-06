#!/bin/sh
set -eu
export AWF_DEV_UID="${AWF_DEV_UID:-$(id -u)}"
export AWF_DEV_GID="${AWF_DEV_GID:-$(id -g)}"
export AWF_DEV_WORKSPACE="${AWF_DEV_WORKSPACE:-$PWD/.dev/workspace}"
export AWF_DEV_CODEX_HOME="${CODEX_HOME:-$HOME/.codex}"
export AWF_DEV_OPENCODE_DATA="${XDG_DATA_HOME:-$HOME/.local/share}/opencode"
for path in "$AWF_DEV_WORKSPACE" "$AWF_DEV_CODEX_HOME" "$AWF_DEV_OPENCODE_DATA"; do
  case "$path" in
    /*) ;;
    *) printf 'Development paths must be absolute: %s\n' "$path" >&2; exit 1 ;;
  esac
done
if [ "${1:-}" = "up" ]; then
  mkdir -p "$AWF_DEV_WORKSPACE" "$AWF_DEV_CODEX_HOME" "$AWF_DEV_OPENCODE_DATA"
fi
exec docker compose -f compose.dev.yaml "$@"
