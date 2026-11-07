#!/bin/sh
set -eu
if [ ! -s .dev/auth/admin-token ]; then
  echo 'Missing development admin token; run mise run dev:up first.' >&2
  exit 1
fi
export AWF_TOKEN="$(cat .dev/auth/admin-token)"
export AWF_SERVER="http://127.0.0.1:${AWF_DEV_SERVER_PORT:-18080}"
exec ./bin/awf "$@"
