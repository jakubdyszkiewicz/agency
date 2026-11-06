# Local Compose development

This environment runs AWF and Paseo in separate containers. The board is loaded
from the checked-out source, and the AWF CLI runs on the host. It requires Linux
Docker Engine with Compose, Git, and mise. The image pins Paseo 0.14.0, Codex
0.167.0, OpenCode 1.19.5, Go 1.26, Node 24, and mise 2026.11.1.

```sh
mise install
mise run dev:up
```

The first start builds the image, installs board dependencies and Go modules, and
creates a small `awf-demo` Git project and workflow. Open the Paseo UI at
http://127.0.0.1:16767 and select **AWF Board**. The board connects to
`http://127.0.0.1:8080` *inside the containers*. Run commands from the host:

```sh
mise run dev:run -- ticket create --project awf-demo --workflow feature --title "Try AWF" -o json
mise run dev:run -- ticket dispatch 1
mise run dev:run -- ticket show 1
```

Use the actual returned ticket ID. The demo workflow uses Codex. The container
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

- `mise run dev:restart` rebuilds and restarts the AWF server after Go changes.
  The server and agents use the resulting executable from shared state; the
  container exposes it as `awf` on the standard PATH. Run `mise run dev:cli:build`
  to update the agent executable without restarting the server.
- `mise run dev:board:reload` reloads the mounted board source after changes.
  Run `mise run dev:board:install` if its package dependencies change.
- `mise run dev:paseo -- status` runs the container's Paseo CLI. Use
  `mise run dev:shell` for an interactive container shell and Git configuration.
  Configure `git config --global user.name` and `user.email` there if agents
  should create commits; those settings persist in the container home.
- `mise run dev:logs` follows service logs; `mise run dev:down` stops containers
  without deleting state. Run `mise run dev:up` to start them again.

The AWF database, Paseo home, and caches live in the Compose `awf-state`
volume. Codex and OpenCode data live in the mounted host directories. The demo project and worktrees are on the host under
`.dev/workspace`; the same absolute path is mounted in both containers so Git
can also resolve worktrees on the host. Set `AWF_DEV_WORKSPACE` to an **absolute**
host directory to use a different location, consistently for all dev tasks.
The Compose project name is fixed, so use one such workspace per environment.
Do not move a populated workspace without updating its registered paths. The
startup task preserves an existing demo workflow and fails with guidance if its
Paseo project key no longer matches.
The source checkout is mounted at `/src`; the board's `node_modules` lives in a
separate Compose volume, independent of the host's dependencies.

The default host ports are `16767` (Paseo) and `18080` (AWF). Override them with
`AWF_DEV_PASEO_PORT` and `AWF_DEV_SERVER_PORT` when running dev tasks; both are
Paseo is published on all host interfaces, and AWF is published only on loopback.
The two containers share network and PID namespaces
so the local Paseo CLI can discover the daemon, and share the state and workspace
mounts. AWF's `AWF_AGENT_SERVER_URL` is set to the internal address so agents
receive a working URL even when dispatch was requested through the host port.

Paseo, the board plugin, providers, and workflow verification run as the invoking
user inside the containers and have write access to the mounted workspace and
source. A short initialization container adjusts the ownership of the named state
and board dependency volumes when needed. The server has no
authentication; Paseo is reachable on all host interfaces. Use this setup on a
trusted network or restrict access to port 16767 with a firewall. Verification runs in the AWF container, so project
checks need their toolchains and dependencies there. The image includes Go,
Node, Git, and mise; install other project tools as needed. For a project that
uses mise, enter `mise run dev:shell`, change to its workspace, and run
`mise trust` and `mise install`. Both containers share the resulting mise home.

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
