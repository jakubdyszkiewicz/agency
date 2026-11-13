#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
data_dir="${XDG_DATA_HOME:-$HOME/.local/share}/awf/board"
paseo_dir="${PASEO_BIN_DIR:-}"
if [[ -z "$paseo_dir" ]]; then
  # The repository may pin a Node that does not provide paseo, so resolve the
  # paseo the user runs outside the repository, not mise's shim.
  paseo_path=
  if command -v mise >/dev/null 2>&1; then
    paseo_path=$(mise -C "$HOME" which paseo 2>/dev/null || true)
  fi
  if [[ -z "$paseo_path" ]]; then
    paseo_path=$(command -v paseo 2>/dev/null || true)
    case "$paseo_path" in */mise/shims/*) paseo_path= ;; esac
  fi
  [[ -n "$paseo_path" ]] && paseo_dir=$(dirname "$paseo_path")
fi
if [[ -z "$paseo_dir" || ! -x "$paseo_dir/paseo" ]]; then
  echo "paseo not found${paseo_dir:+ in $paseo_dir}. Install the Paseo CLI, or set PASEO_BIN_DIR to the directory containing paseo and its node." >&2
  exit 1
fi
export PATH="$paseo_dir:$PATH"
mkdir -p "$data_dir"
cp -R "$root/.dev/board/." "$data_dir/"
existing=$(paseo plugin ls --json | jq -r '.[] | select(.id == "awf-board") | .path')
if [[ -z "$existing" ]]; then
  paseo plugin install "$data_dir"
elif [[ "$existing" != "$data_dir" ]]; then
  echo "awf-board is already installed from $existing. Its configuration was preserved; remove it in Paseo before installing this copy." >&2
  exit 1
fi
paseo plugin reload awf-board
