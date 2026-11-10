#!/bin/sh
set -eu
if [ ! -s .dev/auth/admin-token ]; then
  echo 'Missing development admin token; run mise run dev:up first.' >&2
  exit 1
fi
export AWF_TOKEN="$(cat .dev/auth/admin-token)"
# Reviews are seeded as the stage agent and the reviewer, which needs the key that signs their credentials.
if [ ! -s .dev/auth/signing-key ]; then
  echo 'Missing development signing key; run mise run dev:up first.' >&2
  exit 1
fi
export AWF_SIGNING_KEY="$(cat .dev/auth/signing-key)"
exec ./dev/compose.sh exec -T -e AWF_TOKEN -e AWF_SIGNING_KEY paseo node /opt/awf-dev/seed.mjs
