#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
bin_dir="$HOME/.local/bin"
mkdir -p "$bin_dir"
install -m 755 "$root/bin/agency" "$bin_dir/agency"
printf 'Installed Agency CLI in %s/agency\n' "$bin_dir"
