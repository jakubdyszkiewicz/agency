#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
bin_dir="$HOME/.local/bin"
mkdir -p "$bin_dir"
install -m 755 "$root/bin/awf" "$bin_dir/awf"
printf 'Installed AWF CLI in %s/awf\n' "$bin_dir"
