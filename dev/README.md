# Local Compose development

This environment runs AWF and Paseo in separate containers. The AWF server uses
the main image; agents use the host-built AWF binary mounted into Paseo. The
board is also built on the host and mounted into Paseo. It requires Linux
Docker Engine with Compose, Git, OpenSSL, and mise. The Paseo image pins Paseo 0.14.0, Codex
0.167.0, OpenCode 1.19.5, Go 1.26, Node 24, and mise 2026.11.1.

```sh
mise install
mise run dev:up
```

The task builds both images, the host AWF binary, and the board, then runs
`mise run dev:prepare` before starting Compose. Preparation creates a development signing key and admin token in `.dev/auth` with owner-only permissions, and uses jq to update Paseo's local configuration. The board is configured with the token. Keep this directory private: the signing key can issue any credential. Paseo loads the mounted
board and compiles its entry points. The task
then creates a small `awf-demo` Git project and workflow. Open the Paseo UI at
http://127.0.0.1:16767 and select **AWF Board**. The board connects to
`http://awf:8080` on the Compose network. Run commands from the host:

```sh
mise run dev:run -- ticket create --project awf-demo --workflow feature --title "Try AWF" -o json
mise run dev:run -- ticket dispatch 1
mise run dev:run -- ticket show 1
```

Use the actual returned ticket ID. The demo project also configures a project
lead that uses Codex. Leads never start on their own; start it, and groom
features with it in its Paseo thread:

```sh
mise run dev:run -- project lead start awf-demo
mise run dev:run -- project lead show awf-demo
```

A demo project created before leads existed gets the lead added the next time
`mise run dev:up` or `mise run dev:demo` runs, unless it already has an agent
named `lead`.

To fill the board with sample data, run
`mise run dev:seed`. It registers `storefront`, `payments-api` and `docs-site`
projects with two workflows each and moves tickets through their stages using
Paseo's mock provider, so no credentials are needed. Storefront transitions run
sample command checks (`scripts/check.sh`); some tickets are left waiting for
acceptance and one has a failed check. A fourth project, `design-reviews`, has a
design stage guarded by an agent review. The seed acts as the stage agent and the
reviewer (it signs their credentials with the development signing key) and
leaves four reviewed tickets: one approved after two rounds with resolved
findings and threads, one approved and already moved to implementation, one in
round 2 of 3 with fixed and disputed findings awaiting the reviewer, and one
escalated with two findings that wait for you to **Dismiss** or **Uphold** them
in the board. A `mobile-app` project has a running project lead (a mock agent);
the seed acts as the lead and its workers. The lead has groomed one backlog
ticket and dispatched three: one with a question waiting for the lead, one where
the lead answered and then exchanged messages with the worker, and one whose
question the lead escalated to you. An `internal-tools` project has no lead, so
its worker's question waits for you directly. These tickets are visible only after rebuilding the Paseo image
(`mise run dev:up`) because the seed script is baked into it. Existing seed projects are skipped. The demo workflow uses Codex. The container
mounts the host's `${CODEX_HOME:-$HOME/.codex}` and
`${XDG_DATA_HOME:-$HOME/.local/share}/opencode` directories by default, so
file-backed Codex and OpenCode credentials are available to Paseo. Set
`CODEX_HOME` or `XDG_DATA_HOME` before running the development tasks if you use
non-default host locations. Missing directories are created at startup.

These are writable mounts: provider processes and agents can read and change
credentials, configuration, and sessions in those directories. Codex credentials
stored only in an OS keyring or memory are not available through the file mount;
use `mise run dev:codex:login` or an API key if needed. The pinned OpenCode 1.x
release expects file-based `auth.json`; credentials stored only in a newer
OpenCode version's database may not be visible. `mise run dev:opencode:login`
can authenticate the mounted OpenCode directory.

No real model is contacted by startup. For a credential-free connectivity check,
create a demo ticket and dispatch with `--paseo-provider mock --paseo-model e2e-fast-stream --paseo-mode load-test`; the mock
streams a simulated response and does not actually perform the work.

The services and CLI tools:

- `mise run dev:restart` rebuilds the host binary and the AWF server image.
  Run `mise run dev:cli:build` to update the agent binary
  without restarting the server.
- `mise run dev:board:reload` rebuilds and reloads the board after changes.
- `mise run dev:paseo -- status` runs the container's Paseo CLI. Use
  `mise run dev:shell` for an interactive container shell and Git configuration.
  Configure `git config --global user.name` and `user.email` there if agents
  should create commits; those settings last until the container is recreated.
- `mise run dev:logs` follows service logs; `mise run dev:down` stops containers
  without deleting state. Run `mise run dev:up` to start them again.

The development key and token persist in `.dev/auth`; retain both across restarts. They are for this local environment only. The server receives the signing key, while the Paseo daemon does not inherit the admin token; the board plugin stores its credential in Paseo host settings. `mise run dev:run` reads the token for host CLI requests.

The AWF database lives in the `awf-server-state` volume. Paseo's home lives in
`.dev/paseo-home`. Other files in the container home, including caches, global
Git configuration, and mise-installed tools, are lost when it is recreated.
Codex and OpenCode data live in the mounted host directories. The demo project
and worktrees are on the host under
`.dev/workspace`, mounted into Paseo. Set `AWF_DEV_WORKSPACE` to an **absolute**
host directory to use a different location, consistently for all dev tasks.
The Compose project name is fixed, so use one such workspace per environment.
Do not move a populated workspace without updating its registered paths. The
startup task preserves an existing demo workflow and fails with guidance if its
Paseo project key no longer matches.
The board artifact is built under `.dev/board`; its dependencies are installed
on the host. The source checkout is not mounted into the services.

The default host ports are `16767` (Paseo) and `18080` (AWF). Override them with
`AWF_DEV_PASEO_PORT` and `AWF_DEV_SERVER_PORT` when running dev tasks. Paseo is
published on all host interfaces, and AWF is published only on loopback.
The services communicate over the Compose network and have separate state and
process namespaces. AWF's `AWF_SERVER_ADVERTISED_URL` is set to the internal address so agents
receive a working URL even when dispatch was requested through the host port.

Paseo, the board plugin, and providers run as root inside the containers and
have write access to the mounted workspace. AWF requires bearer tokens, but Paseo is reachable on all host interfaces and its board settings contain an admin token. Use this setup on a
trusted network or restrict access to port 16767 with a firewall. Command
checks run in the agent's Paseo workspace. The image includes Go, Node, Git, and
mise; install other project tools as needed. For a project that
uses mise, enter `mise run dev:shell`, change to its workspace, and run
`mise trust` and `mise install`.

To register another project, clone or create it inside the workspace, then run
`mise run dev:paseo -- project create <absolute-path>`. Find its project key with
`mise run dev:shell` and inspect `$PASEO_HOME/projects/projects.json`, then apply
your workflow using `mise run dev:run -- apply -f <workflow.yaml>`. A Git
worktree whose `.git` points outside the mounted workspace may require additional
mounts; a normal clone inside the workspace avoids that problem.

To verify the browser connection after installing browser dependencies:

```sh
mise run board:test:e2e:deps
AWF_DEV_E2E=1 mise run board:test:e2e -- compose.spec.ts
```

This opens the board and dispatches a mock agent in the default demo workflow;
it archives and deletes its own test ticket.
