#!/usr/bin/env bash
# Runs QA recording scripts (plugins/paseo-agency-ui/e2e/qa/*.qa.ts) and prints
# the path of every webm they recorded. Arguments go to Playwright.
set -uo pipefail
cd "$(dirname "$0")/../plugins/paseo-agency-ui"
rm -rf qa-results
npx playwright test --config playwright.qa.config.ts "$@"
status=$?
find "$PWD/qa-results" -name video.webm -print 2>/dev/null
exit "$status"
