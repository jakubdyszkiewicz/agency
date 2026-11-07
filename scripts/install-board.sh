#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
data_dir="${XDG_DATA_HOME:-$HOME/.local/share}/awf/board"
paseo_dir="${PASEO_BIN_DIR:-$(dirname "$(command -v paseo)")}"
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
