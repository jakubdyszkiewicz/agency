#!/bin/sh
set -eu
if [ ! -s .dev/auth/admin-token ]; then
  echo 'Missing development admin token; run mise run dev:up first.' >&2
  exit 1
fi
export AGENCY_TOKEN="$(cat .dev/auth/admin-token)"
exec ./dev/compose.sh exec -T -e AGENCY_TOKEN paseo node /opt/agency-dev/demo.mjs
