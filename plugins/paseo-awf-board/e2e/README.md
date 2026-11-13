# Board browser tests

Run from the repository root with mise, Git and a local Docker daemon:

```sh
mise install
mise run board:install
mise run board:test:e2e:deps
mise run board:test:e2e
```

Run a single spec with `mise run board:test:e2e -- -g "title"` or
`mise run board:test:e2e -- e2e/board.spec.ts:LINE`. react-native-web does not
render `aria-expanded="false"`, so assert whether content is visible instead.
The full run takes a few minutes; run it in the background if your shell has a
timeout.

Playwright and Chromium run on the host. Each Playwright worker starts its own
disposable instance of the same `integration/compose.yaml` stack used by
`mise run integration`, with `integration/compose.board.yaml` enabling the UI,
board plugin, and published ports. AWF and Paseo run in separate containers.
Each suite starts and removes its own stack; only the Compose definition and
Docker build layers are shared, not running containers or test data.

No desktop app, host Paseo installation, LLM credentials or existing AWF server
is needed. The test image runs the same Paseo version as the locally installed
server package (0.15.3). Startup verifies
the actual daemon version, disabled relay and available mock provider.

## Coverage

The main scenario creates a ticket through the board, dispatches a real Paseo
worktree/agent, opens its thread, exercises human
approval, checks delivery of the wake-up, and archives the linked workspace.
A review scenario drives a real review to escalation through the CLI as the stage
agent and the reviewer, then decides the findings in the browser. A project lead
scenario starts the lead from the board, acts as the lead and its worker through
the CLI to dispatch a ticket, ask and escalate a question, then answers it and
messages the worker in the browser, and stops the lead. Other scenarios cover screenshot/report attachments and previews, desktop/mobile
attachment review, connection recovery, settings, search, isolation guards,
navigation between named agents after a handoff, and a list row with several
chips at board widths just above and below the wide-layout breakpoint. A trace scenario drives a ticket through dispatch and a failing, then running and
passing, transition check and asserts nesting, the error and its link to the
check output, Errors only and the refresh of a running span; another watches a
fake GitHub pull request and asserts that the unchanged polls fold into one row
that expands. Go integration tests cover the
runtime lifecycle independently of the browser.

The mock provider emits scripted conversation events; it does not execute shell
commands or follow workflow instructions. The test driver invokes the real AWF
CLI through `docker exec` for stage transitions. No real-provider E2E tests or
model calls are included.

## Ports and filesystem isolation

Inside the Compose network, AWF listens on port 8080 and Paseo on port 6767. The
board plugin connects to `http://awf:8080`. Docker
allocates and reserves the published host ports; the harness reads their
mappings through `docker inspect`. There is no free-port probe or socket
release/rebind window. Both host mappings bind only to 127.0.0.1.

The browser connects only to the published Paseo endpoint, including WebSocket
traffic. Direct test API calls use the separately published AWF endpoint. Browser
requests outside its allocated endpoint are blocked. Normal host ports 6767,
6768 and 8080 are rejected, even though those port numbers are safe inside the
container's network namespace.

CLI commands, provider processes, projects and worktrees stay in the owned
Paseo container; the AWF database stays in its own container. The harness copies
fixture files into the stack rather than mounting the developer's repository or
home. Neither host credentials nor the Docker socket are mounted. Tests cannot
select an existing Paseo installation or arbitrary dependency container.
Multiple workers get independent stacks and host-port mappings.

## Cleanup and diagnostics

Worker teardown saves both services' stdout/stderr and Paseo's daemon log beneath
`plugins/paseo-awf-board/test-results/`, then removes its stack, volumes and image
tags. Browser screenshots, traces and downloads stay on the
host. Teardown runs after test failure and normal Playwright interruption;
SIGKILL or a machine crash cannot run teardown. Leftover UI containers can be
identified with `docker ps -a --filter label=awf.test=board`.

```sh
mise run board:test:e2e:trace -- test-results/<failed-test>/trace.zip
mise run board:test:e2e -- --headed
mise run board:test:e2e -- --grep 'create, dispatch'
```
