#!/usr/bin/env bash
# Prepare the host for the board browser tests: install the Chromium build pinned
# by @playwright/test, and its system libraries only when Chromium cannot start.
#
# The browser lives in Playwright's cache (PLAYWRIGHT_BROWSERS_PATH, default
# ~/.cache/ms-playwright), which `playwright install` honours; a present browser
# makes the install a no-op. Libraries are checked by launching headless Chromium,
# the most faithful test of what the specs need (a dry run of install-deps would
# still run apt-get update). A launch takes about a second and runs no apt command.
set -euo pipefail

cd "$(dirname "$0")/../plugins/paseo-awf-board"

npx playwright install chromium

can_launch() {
  node -e "require('@playwright/test').chromium.launch().then(b => b.close()).catch(e => { console.error(e.message.split('\n').slice(0, 6).join('\n')); process.exit(1); })"
}

if can_launch >/dev/null 2>&1; then
  exit 0
fi

echo 'Chromium cannot start; its system libraries are probably missing.' >&2
if [ "$(id -u)" -ne 0 ] || ! command -v apt-get >/dev/null 2>&1; then
  cat >&2 <<'MSG'
error: cannot install Chromium's system libraries automatically (this needs root and apt-get).
Install them yourself, for example as root on Debian/Ubuntu:
  cd plugins/paseo-awf-board && npx playwright install-deps chromium
or see https://playwright.dev/docs/browsers for your platform, then rerun the task.
MSG
  exit 1
fi

echo 'Installing Chromium system libraries (first use in this environment)...' >&2
npx playwright install-deps chromium
if ! out="$(can_launch 2>&1)"; then
  echo 'error: Chromium still cannot start after installing its system libraries:' >&2
  echo "$out" >&2
  exit 1
fi
