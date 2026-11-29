#!/usr/bin/env bash
set -euo pipefail

workspace="${AGENCY_DEV_WORKSPACE:-$PWD/.dev/workspace}"
if [[ "$workspace" != /* ]]; then
  echo 'AGENCY_DEV_WORKSPACE must be an absolute path' >&2
  exit 1
fi

umask 077
auth_dir="$PWD/.dev/auth"
mkdir -p "$auth_dir"
if [[ ! -s "$auth_dir/signing-key" && -s "$auth_dir/admin-token" ]]; then
  echo "Development signing key is missing but its admin token exists; restore the key or remove the stale token." >&2
  exit 1
fi
if [[ ! -s "$auth_dir/signing-key" ]]; then
  openssl rand -hex 32 > "$auth_dir/signing-key"
fi
if [[ ! -s "$auth_dir/admin-token" ]]; then
  AGENCY_SIGNING_KEY="$(cat "$auth_dir/signing-key")" ./bin/agency token issue --name dev-admin > "$auth_dir/admin-token"
fi

home_dir="$PWD/.dev/paseo-home"
config="$home_dir/config.json"
settings="$home_dir/plugin-settings/agency-ui"
mkdir -p "$settings"
tmp="$(mktemp "$home_dir/.config.XXXXXXXX")"
trap 'rm -f "$tmp"' EXIT

filter='
  .pluginsEnabled = true |
  .plugins = (.plugins // {}) |
  .plugins["agency-ui"] = {source: "directory", path: "/opt/agency-ui", enabled: true} |
  .worktrees = (.worktrees // {}) |
  .worktrees.root = $workspace + "/.worktrees"
'
if [[ -e "$config" ]]; then
  jq --arg workspace "${workspace%/}" "$filter" "$config" > "$tmp"
else
  jq -n --arg workspace "${workspace%/}" "{version: 1} | $filter" > "$tmp"
fi
mv "$tmp" "$config"

# A connection file that is empty or not JSON (for example left by an
# interrupted run) is replaced, like a missing one. Both paths write through
# $tmp, so a failing jq never leaves a broken file behind.
if [[ ! -s "$settings/connection.json" ]] || ! jq -e . "$settings/connection.json" >/dev/null 2>&1; then
  jq -n --rawfile token "$auth_dir/admin-token" '{version:1, values:{serverUrl:"http://agency:8080",base:"main",token:($token | rtrimstr("\n"))}}' > "$tmp"
else
  jq --rawfile token "$auth_dir/admin-token" 'if .values.serverUrl == "http://agency:8080" then .values.token = ($token | rtrimstr("\n")) else . end' "$settings/connection.json" > "$tmp"
fi
mv "$tmp" "$settings/connection.json"
