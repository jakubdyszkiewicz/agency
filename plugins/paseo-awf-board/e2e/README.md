# Board browser tests

Run from the repository root with mise and Git installed:

```sh
mise install
mise run board:install
mise run board:test:e2e:deps
mise run board:test:e2e
```

No desktop app, installed Paseo CLI, LLM credentials, or running AWF server is
needed. The suite pins Paseo server/CLI 0.14.0 and uses its bundled web app and
built-in development `mock` provider (`e2e-fast-stream`, `load-test` mode).
Playwright runs Chromium headlessly on macOS or Linux. The Board GitHub Actions
job runs these commands on Ubuntu and uploads failure artifacts.

CI also runs the suite against Paseo 0.13.0 to check compatibility with both
supported minor versions. The fixture verifies the isolated daemon's version
matches the locally installed server package; it never upgrades the live daemon.

The main scenario creates a ticket through the board, dispatches a real Paseo
worktree/agent, opens its thread and checks the handoff, exercises a failing
command verification, fixes the artifact in that worker's directory, waits at
a human gate, accepts through the board, observes the actual AWF wake-up in
Paseo's timeline, retries the transition, and archives from the board. It
checks both Paseo's active workspace list and the rendered sidebar, then opens
the archived ticket. Other cases cover connection validation/recovery, search,
settings persistence and isolation guards.

The mock provider emits synthetic conversation events; it does **not** execute
AWF commands or reason about the workflow. The test driver invokes the real
AWF CLI for stage transitions. It retries the final transition only after the
real approval message reaches the assigned Paseo thread. These tests cover UI,
RPC, CLI, database, daemon and workspace integration. A real-provider smoke test
is still useful for evaluating whether an LLM follows the instructions.

## Isolation

Each Playwright worker owns a fresh temporary directory containing:

- A Paseo home, configuration, plugin settings and worktrees.
- A Git repository with its own initial commit and project registration.
- A compiled AWF binary, SQLite database and server.
- Separate random loopback ports for AWF and Paseo.

Relay, speech and real built-in agent providers are disabled. The plugin is
installed only in that temporary Paseo home. All CLI calls explicitly select
that home; an executable wrapper gives AWF's subprocesses the same target.
The real desktop CLI is never invoked. Settings are seeded before the plugin
loads, avoiding its normal AWF default on port 8080. Fresh browser contexts
block HTTP/WebSocket connections outside the allocated test ports. Ports 6767,
6768 and 8080 are explicitly rejected. The test cannot be pointed at an existing
Paseo installation through an environment option.

Teardown stops only the owned daemon/process groups and removes temporary data
and this run's individual AWF dispatch binary caches. It also runs on test
failure and normal Playwright interruption. As with any process, SIGKILL or a
machine crash cannot run teardown.

Failure screenshots, traces, approval timeline attachments and daemon logs live
under `test-results/` (Git-ignored). For example:

```sh
mise run board:test:e2e:trace -- test-results/<failed-test>/trace.zip
mise run board:test:e2e -- --headed
mise run board:test:e2e -- --grep 'create, dispatch'
```
