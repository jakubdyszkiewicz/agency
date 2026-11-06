#!/bin/sh
set -eu
owner="$AWF_DEV_UID:$AWF_DEV_GID"
for dir in /state /board-modules; do
  if [ "$(stat -c '%u:%g' "$dir")" != "$owner" ]; then
    chown -R "$owner" "$dir"
  fi
done
# Prepare mount points in the managed volume before optional host bind mounts.
# These paths are not mounted to host credentials in this initialization service.
for dir in /state/home /state/home/.codex /state/home/.local /state/home/.local/share /state/home/.local/share/opencode; do
  mkdir -p "$dir"
  chown "$owner" "$dir"
done
