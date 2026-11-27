---
title: Environment variables
weight: 3
---

Agency reads environment variables from the process that runs it. It does not automatically read `.env`. Empty client/server setting values fall back to their defaults. CLI `--server` overrides `AGENCY_SERVER`; server settings below are environment settings, not `serve` flags. Each `AWF_*` variable from before the rename still applies when its `AGENCY_*` counterpart is unset or empty; see [Upgrading from AWF](/guides/operations.md#upgrading-from-awf).

## Server

Set these on the `agency serve` process, including when it runs as a service or container.

| Variable | Default | Purpose |
| --- | --- | --- |
| `AGENCY_SIGNING_KEY` | Required | Signing/verification secret of at least 32 bytes. Also used for offline admin token issuance. |
| `AGENCY_SERVER_ADDR` | `127.0.0.1:8080` | Listen address in `host:port` form. Use `0.0.0.0:8080` for container/network access. |
| `AGENCY_SERVER_DB_PATH` | `agency.db` | SQLite file path, relative to the process working directory unless absolute. The file is created on first start; its directory must exist. |
| `AGENCY_SERVER_TRACE_DB_PATH` | `AGENCY_SERVER_DB_PATH` with `.db` replaced by `-trace.db` | SQLite file for [ticket traces](/guides/ticket-traces.md#storage). If it cannot be opened, tracing is disabled and tickets keep working. |
| `AGENCY_SERVER_ADVERTISED_URL` | Derived from bound listener | HTTP(S) URL reachable by agents, used for leads, dispatch instructions, handoffs, approvals, and collaboration deliveries. No query or fragment. Wildcard listener addresses fall back to loopback when deriving a URL. |
| `AGENCY_SERVER_PASEO_HOST` | `127.0.0.1:6767` | Paseo daemon endpoint the server connects to over WebSocket: a port, `host:port`, a `ws://` or `wss://` URL, or a Unix socket path (`unix:///path`). The server does not need the `paseo` CLI. |
| `AGENCY_SERVER_PASEO_PASSWORD` | Unset | Password for the Paseo daemon, when required. |
| `AGENCY_SERVER_GITHUB_TOKEN` | Unset | Read-only GitHub token used by the server to observe PRs. Required to start a PR watch. |
| `AGENCY_SERVER_GITHUB_TOKEN_FILE` | Unset | Path to a GitHub token file, read for each `gh` command; takes precedence over `AGENCY_SERVER_GITHUB_TOKEN`. |
| `AGENCY_SERVER_AGENT_STATE_INTERVAL` | `3s` | How often the server observes the Paseo agents of active tickets. Positive Go duration of at most `10m`. Each observation is one daemon connection with a request per agent. |
| `AGENCY_SERVER_RETRO_NOTIFY_DELAY` | `1m` | How long a project lead's notice of new retros waits (only when the project sets `spec.retro.notifyLead: true`) before its first send, so that retros recorded close together share one notice. Positive Go duration of at most `10m`. See [Review retros](/guides/project-leads.md#review-retros). |
| `AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT` | `15m` | How long after a retro request was created archiving its done ticket needs `--force` (API `force=true`) while the asked session has not answered. After it, a silent agent no longer blocks archiving. Positive Go duration of at most `24h`. See [Collect retros automatically](/guides/workflows.md#collect-retros-automatically). |
| `AGENCY_SERVER_AGENT_IDLE_GRACE` | `10s` | How long a ticket's agent stays idle before the ticket shows `awaiting_input`. Agents are briefly idle between turns and while Agency delivers a message, so a short grace can flag a ticket that is about to continue. Positive Go duration of at most `10m`. |
| `AGENCY_SERVER_GITHUB_POLL_INTERVAL` | `60s` | Time between PR polling passes. Positive Go duration of at most `15m`; invalid values prevent server startup. Every poll spends GitHub rate limit, so keep production intervals in the tens of seconds. |

`AGENCY_SERVER` is a client setting; changing it does not change where the server listens. `AGENCY_SERVER_ADVERTISED_URL` does not change the listen address. Server operations use the Paseo API and do not read `PASEO_HOME`, `PASEO_HOST` or `PASEO_PASSWORD`.

The server needs `gh` on PATH for PR stages; it invokes `gh` with its read-only token as `GH_TOKEN`, independently of the host's saved login. Configure the agent's GitHub bot credentials separately in its own runtime environment. See [Pull request stages](/guides/pull-requests.md) for permissions.

## Client and token issuance

| Variable | Default | Purpose |
| --- | --- | --- |
| `AGENCY_SERVER` | `http://127.0.0.1:8080` | Base URL for CLI requests. Override per command with `--server URL`. |
| `AGENCY_TOKEN` | Unset | Bearer token attached to API requests. Required for authenticated data operations. |
| `AGENCY_SIGNING_KEY` | Required for issuance | Same signing key as the server, used by `agency token issue`; issuance works offline. Ordinary API clients do not need this key. |

```sh
export AGENCY_SERVER=https://agency.example.internal
export AGENCY_TOKEN="$(cat "$HOME/.config/agency/admin-token")"
agency ticket show 1 -o json
```

## Worker identity

Agency dispatch supplies worker context. Manual administration can set the following defaults; flags override claim defaults where available.

| Variable | Default | Purpose |
| --- | --- | --- |
| `PASEO_AGENT_ID` | Unset | Paseo-provided session identity; default for `claim --agent-id` and identifies the agent requesting a transition. |
| `AGENCY_PASEO_HOST_ID` | Daemon discovery | Default for `claim --host-id`; otherwise Agency discovers the host via `paseo status --json`. |
| `AGENCY_PASEO_WORKSPACE_ID` | Unset | Default optional `claim --workspace-id`. |
| `AGENCY_DISPATCH_ID` | Unset | Associates a worker claim with its reserved dispatch. Usually injected by dispatch. |

Dispatched workers also receive their own `AGENCY_SERVER` and a scoped `AGENCY_TOKEN`, and Paseo sets `PASEO_AGENT_ID`. Paseo 0.15.0 or later keeps the launch environment when it resumes an agent, so Agency's instructions, handoffs and wake-ups use plain `agency` commands and do not repeat the server URL or session ID. Project leads receive those two variables with a project- and lead-session-scoped token; there are no new lead-specific environment variables. For lead credentials, ticket creation/listing and question listing default to the token's project. A lead uses Agency for worker collaboration and receives no Paseo connection settings. A ticket-agent credential does not grant admin authority to apply projects, claim workers, or accept gates. Changing an identity variable does not grant access beyond the signed token and active session assignment.

## Local installation

These are consumed by installation scripts, not general Agency server configuration.

| Variable | Default | Purpose |
| --- | --- | --- |
| `PASEO_BIN_DIR` | `paseo` found by `mise -C "$HOME" which paseo`, else PATH (mise shims ignored) | Directory containing `paseo` and its Node executable for UI installation; overrides the lookup. |
| `XDG_CONFIG_HOME` | `$HOME/.config` | Base directory for `agency/server.env` and `agency/admin-token`. |
| `XDG_DATA_HOME` | `$HOME/.local/share` | Base directory for the persistent installation's `agency/agency.db`. |
| `PATH` | Inherited | Must resolve `paseo` for the server and `agency` on the Paseo host. |

The persistent service reads `$XDG_CONFIG_HOME/agency/server.env` (using the default above when unset). Restart `agency` after editing it. Its database defaults to the XDG data path, unlike a direct `agency serve` invocation.

## Container example

Supply settings through your container environment; persist the database and key securely:

```sh
export AGENCY_SIGNING_KEY="$(openssl rand -hex 32)"
export AGENCY_SERVER_ADDR=0.0.0.0:8080
export AGENCY_SERVER_DB_PATH=/data/agency.db
export AGENCY_SERVER_ADVERTISED_URL=http://agency:8080
export AGENCY_SERVER_PASEO_HOST=paseo:6767
```

Use an advertised URL reachable from the actual worker environment; Compose service DNS is only available on its network. Keep the key stable across restarts. See [Operations](/guides/operations.md) for backups and credential handling.

## Documentation preview

A running server publishes the documentation at `/docs/` on `AGENCY_SERVER_ADDR`; it needs no extra settings. `mise run docs:serve` serves the static documentation on `0.0.0.0:4321`. Set `PORT` and `HOST` to change the preview listener. These are documentation tooling settings and do not configure Agency.
