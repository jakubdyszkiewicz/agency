# Board browser tests

Run from the repository root with mise, Git and a local Docker daemon:

```sh
mise install
mise run board:install
mise run board:test:e2e:deps
mise run board:test:e2e
```

Playwright and Chromium run on the host. Each Playwright worker builds the shared
`integration/Dockerfile` test image and starts its own disposable container with
AWF and Paseo. Docker build layers are reused between workers and suites. The
minimal production Dockerfile is not changed by the test harness.

No desktop app, host Paseo installation, LLM credentials or existing AWF server
is needed. The test image runs the same Paseo version as the locally installed
server package (0.14.0). CI runs only against 0.14.0. Startup verifies
the actual daemon version, disabled relay and available mock provider.

## Coverage

The main scenario creates a ticket through the board, dispatches a real Paseo
worktree/agent, opens its thread, exercises command verification and human
approval, checks delivery of the wake-up, and archives the linked workspace.
Other scenarios cover screenshot/report upload and previews, desktop/mobile
attachment review, connection recovery, settings, search, isolation guards, and
navigation between named agents after a handoff. Go integration tests cover the
runtime lifecycle independently of the browser.

The mock provider emits scripted conversation events; it does not execute shell
commands or follow workflow instructions. The test driver invokes the real AWF
CLI through `docker exec` for stage transitions. No real-provider E2E tests or
model calls are included.

## Ports and filesystem isolation

Inside each container, AWF listens on port 8080 and Paseo on port 6767. The board
plugin connects to `http://127.0.0.1:8080` from inside that container. Docker
allocates and reserves the published host ports; the harness reads their
mappings through `docker inspect`. There is no free-port probe or socket
release/rebind window. Both host mappings bind only to 127.0.0.1.

The browser connects only to the published Paseo endpoint, including WebSocket
traffic. Direct test API calls use the separately published AWF endpoint. Browser
requests outside its allocated endpoint are blocked. Normal host ports 6767,
6768 and 8080 are rejected, even though those port numbers are safe inside the
container's network namespace.

All CLI commands, provider processes, projects, worktrees, databases, homes and
dispatch caches stay inside the owned container. The harness copies fixture
files into it rather than mounting the developer's repository or home. Neither
host credentials nor the Docker socket are mounted into the container. Tests
cannot select an existing Paseo installation or arbitrary dependency container.
Multiple workers get independent containers and host-port mappings.

## Cleanup and diagnostics

Worker teardown saves container stdout/stderr and Paseo's daemon log beneath
`plugins/paseo-awf-board/test-results/`, then removes its container, anonymous
volumes and image tag. Browser screenshots, traces and downloads stay on the
host. Teardown runs after test failure and normal Playwright interruption;
SIGKILL or a machine crash cannot run teardown. Leftover UI containers can be
identified with `docker ps -a --filter label=awf.test=board`.

```sh
mise run board:test:e2e:trace -- test-results/<failed-test>/trace.zip
mise run board:test:e2e -- --headed
mise run board:test:e2e -- --grep 'create, dispatch'
```
