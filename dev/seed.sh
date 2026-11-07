#!/bin/sh
set -eu
if [ ! -s .dev/auth/admin-token ]; then
  echo 'Missing development admin token; run mise run dev:up first.' >&2
  exit 1
fi
export AWF_TOKEN="$(cat .dev/auth/admin-token)"
exec ./dev/compose.sh exec -T -e AWF_TOKEN paseo node /opt/awf-dev/seed.mjs
