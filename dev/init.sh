#!/bin/sh
set -eu
owner="$AWF_DEV_UID:$AWF_DEV_GID"
for dir in /state /awf-state /board-modules; do
  if [ "$(stat -c '%u:%g' "$dir")" != "$owner" ]; then
    chown -R "$owner" "$dir"
  fi
done
# Migrate the former shared database once, using SQLite's online backup so a
# still-running old server cannot leave the new database inconsistent.
mkdir -p /awf-state/awf
if [ -f /state/awf/awf.db ] && [ ! -e /awf-state/awf/awf.db ]; then
  sqlite3 /state/awf/awf.db '.backup /awf-state/awf/awf.db'
fi
chown -R "$owner" /awf-state/awf
# Prepare mount points in the managed volume before optional host bind mounts.
# These paths are not mounted to host credentials in this initialization service.
for dir in /state/home /state/home/.codex /state/home/.local /state/home/.local/share /state/home/.local/share/opencode; do
  mkdir -p "$dir"
  chown "$owner" "$dir"
done
