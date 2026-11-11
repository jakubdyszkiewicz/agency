#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
config_dir="${XDG_CONFIG_HOME:-$HOME/.config}/awf"
data_dir="${XDG_DATA_HOME:-$HOME/.local/share}/awf"
bin_dir="$HOME/.local/bin"
unit_dir="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
paseo_dir="${PASEO_BIN_DIR:-$(dirname "$(command -v paseo)")}"
if ! PATH="$paseo_dir:$PATH" paseo --version >/dev/null; then
  echo 'A working paseo CLI is required. Set PASEO_BIN_DIR to the directory containing paseo and its node executable.' >&2
  exit 1
fi
# Pull request stages need gh on the server's PATH and a read-only token.
gh_dir=""
if command -v gh >/dev/null 2>&1 && gh --version >/dev/null 2>&1; then
  gh_dir="$(dirname "$(command -v gh)")"
else
  echo 'Warning: the gh CLI is not installed. AWF needs it to watch pull requests; install it and rerun this task before applying a workflow with a pullRequest stage.' >&2
fi
umask 077
mkdir -p "$config_dir" "$data_dir" "$bin_dir" "$unit_dir"
install -m 755 "$root/bin/awf" "$bin_dir/awf"
if [[ ! -e "$config_dir/server.env" ]]; then
  key=$(openssl rand -hex 32)
  printf 'AWF_SIGNING_KEY=%s\n' "$key" > "$config_dir/server.env"
fi
if [[ ! -e "$config_dir/admin-token" ]]; then
  key=$(sed -n 's/^AWF_SIGNING_KEY=//p' "$config_dir/server.env")
  if [[ -z "$key" ]]; then echo "Set AWF_SIGNING_KEY in $config_dir/server.env" >&2; exit 1; fi
  AWF_SIGNING_KEY="$key" "$bin_dir/awf" token issue --name local-admin > "$config_dir/admin-token"
fi
# systemd specifiers and quoting have special meaning in unit files.
for value in "$bin_dir" "$paseo_dir" "$gh_dir" "$config_dir" "$data_dir"; do
  if [[ "$value" == *[\%\"\\[:space:]]* ]]; then echo 'Install paths cannot contain whitespace, %, quotes or backslashes.' >&2; exit 1; fi
done
cat > "$unit_dir/awf.service" <<UNIT
[Unit]
Description=AWF server
After=network.target

[Service]
Type=simple
Environment="PATH=$bin_dir:$paseo_dir${gh_dir:+:$gh_dir}:/usr/local/bin:/usr/bin:/bin"
Environment="AWF_SERVER_DB_PATH=$data_dir/awf.db"
EnvironmentFile=$config_dir/server.env
ExecStart="$bin_dir/awf" serve
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
UNIT
systemctl --user daemon-reload
systemctl --user enable --now awf.service
systemctl --user restart awf.service
sleep 1
systemctl --user is-active --quiet awf.service || { echo 'AWF failed to start; inspect journalctl --user -u awf' >&2; exit 1; }
printf 'AWF installed. Export AWF_TOKEN="$(cat %s/admin-token)" in your shell.\n' "$config_dir"
if ! grep -q '^AWF_SERVER_GITHUB_TOKEN=' "$config_dir/server.env"; then
  printf 'For pull request stages, add a read-only AWF_SERVER_GITHUB_TOKEN=... line to %s/server.env and restart awf.service.\n' "$config_dir"
fi
