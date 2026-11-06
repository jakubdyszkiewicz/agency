#!/usr/bin/env bash
set -euo pipefail

workspace="${AWF_DEV_WORKSPACE:-$PWD/.dev/workspace}"
if [[ "$workspace" != /* ]]; then
  echo 'AWF_DEV_WORKSPACE must be an absolute path' >&2
  exit 1
fi

umask 077
home_dir="$PWD/.dev/paseo-home"
config="$home_dir/config.json"
settings="$home_dir/plugin-settings/awf-board"
mkdir -p "$settings"
tmp="$(mktemp "$home_dir/.config.XXXXXXXX")"
trap 'rm -f "$tmp"' EXIT

filter='
  .pluginsEnabled = true |
  .plugins = (.plugins // {}) |
  .plugins["awf-board"] = {source: "directory", path: "/opt/awf-board", enabled: true} |
  .worktrees = (.worktrees // {}) |
  .worktrees.root = $workspace + "/.worktrees"
'
if [[ -e "$config" ]]; then
  jq --arg workspace "${workspace%/}" "$filter" "$config" > "$tmp"
else
  jq -n --arg workspace "${workspace%/}" "{version: 1} | $filter" > "$tmp"
fi
mv "$tmp" "$config"

if [[ ! -e "$settings/connection.json" ]]; then
  printf '%s\n' '{"version":1,"values":{"serverUrl":"http://awf:8080","base":"main"}}' > "$settings/connection.json"
fi
