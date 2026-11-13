#!/usr/bin/env bash
# Run the board browser tests only when the branch changes something they depend on.
# Compares committed changes with the merge base of HEAD and ${AWF_BASE_BRANCH:-origin/main};
# never fetches. If the merge base cannot be found, the tests run.
set -euo pipefail

cd "$(dirname "$0")/.."
base="${AWF_BASE_BRANCH:-origin/main}"

# Paths the board build or its e2e stack depends on (see mise.toml).
paths=(
  plugins/paseo-awf-board
  openapi
  cmd internal paseo-go-sdk
  go.mod go.sum
  docs examples
  integration
  scripts
  Dockerfile compose.dev.yaml
  mise.toml
)

if ! merge_base=$(git merge-base "$base" HEAD 2>/dev/null); then
  echo "board e2e: no merge base with $base, running the tests"
  exec mise run board:test:e2e
fi

if [ -z "$(git diff --name-only "$merge_base" HEAD -- "${paths[@]}")" ]; then
  echo "skipped: no board changes"
  exit 0
fi
exec mise run board:test:e2e
