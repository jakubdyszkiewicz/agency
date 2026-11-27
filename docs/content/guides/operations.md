---
title: Running Agency
weight: 6
---

## Persistent Docker installation

Install the host CLI with `mise install` and `mise run local:install`. Install
and reload the Agency UI with `mise run ui:install` and `mise run
local:ui:install`; the UI task uses the `paseo` you run outside the repository (found with `mise -C "$HOME" which paseo`, then PATH), even if the repository pins another Node. Set `PASEO_BIN_DIR` to the directory containing `paseo` and its Node to override the lookup; the task fails naming it when `paseo` is not found.

For a server on the same Linux host as Paseo, build the repository's Dockerfile
(it needs BuildKit, which Compose and `docker buildx build` use) and use host networking. For example, in a Compose file:

```yaml
services:
  agency:
    build: /path/to/agency
    network_mode: host
    env_file: /path/to/private/agency-server.env
    environment:
      AGENCY_SERVER_ADDR: 127.0.0.1:8080
      AGENCY_SERVER_DB_PATH: /data/agency.db
      AGENCY_SERVER_PASEO_HOST: 127.0.0.1:6767
      AGENCY_SERVER_GITHUB_TOKEN_FILE: /run/github-token/token
    volumes:
      - /path/to/persistent/agency-data:/data
      - /path/to/github-token-directory:/run/github-token:ro
    restart: unless-stopped
```

Store `AGENCY_SIGNING_KEY` (at least 32 bytes) in the private env file and preserve
it together with the database. Set `AGENCY_SERVER_PASEO_HOST` to the actual host
endpoint and `AGENCY_SERVER_ADVERTISED_URL` to an address workers can reach. The
example binds loopback; provide a suitable listener or proxy for remote workers.
Mount a rotating token's **directory**, not the token file, so atomic replacement
is visible inside the container. Start with `docker compose up -d --build agency`;
inspect logs with `docker compose logs agency`. Paseo must also be running.

Issue an admin token using `AGENCY_SIGNING_KEY` and `agency token issue --name
operator` in a trusted environment. Add `~/.local/bin` to PATH. The UI task
stops if the existing plugin belongs to another directory; removing a Paseo
plugin deletes its saved settings, so record them first.

## Server documentation

The server publishes this documentation site at `/docs/`, for example
`http://127.0.0.1:8080/docs/`, and redirects `/` there. The pages are embedded in
the binary at build time, so they match the server's version, and are served
without authentication; they contain no project data. The API stays under
`/api/v1/` and keeps requiring a bearer token. The Docker image always includes
the site; `mise run build` builds it first. A binary compiled with plain `go
build` before `mise run docs:build` answers `404` at `/docs/`.

## UI connection

Enter the Agency server URL and an admin token in the Agency UI's connection settings. Paseo stores the token in host plugin settings. Protect access to those settings. The board and CLI talk to the same server; select a URL reachable from the board's host environment.

## Credentials

Every API request uses `Authorization: Bearer TOKEN`. The signing key must be at least 32 bytes. Keep it private: possession allows offline issuance of admin credentials.

```sh
export AGENCY_TOKEN="$(agency token issue --name operator)"
# Restricted read-only token:
agency token issue --name observer --scope 'projects:read tickets:read'
```

Admin scopes are `projects:read`, `projects:manage`, `tickets:read`, `tickets:manage`, `workers:manage`, and `guards:approve`. Tokens expire one year after issuance. Issue a new token with the same signing key when one expires. There is no per-admin-token revocation command; changing the signing key invalidates credentials signed by the old key.

Ticket-agent tokens are scoped to a ticket and active session. They cannot apply projects, claim workers, or approve gates. The server and Paseo should run on a trusted host: launch commands include scoped worker tokens, which may be visible to local processes allowed to inspect process arguments.

## GitHub access for PR stages

Install `gh` on the Agency server (included in the Agency Docker image). Set `AGENCY_SERVER_GITHUB_TOKEN` to a repository-limited read-only token, or set `AGENCY_SERVER_GITHUB_TOKEN_FILE` to a file containing one. The file takes precedence and is read for each `gh` command, supporting rotating tokens. `AGENCY_SERVER_GITHUB_POLL_INTERVAL` defaults to `60s` and may be at most `15m`; shorter intervals spend more of the token's GitHub rate limit.

The agent's environment needs a separate bot credential for Git pushes, PR creation, comments, and workflow reruns. Configure branch protection to require approval and prevent that bot from merging or bypassing base-branch rules. The Agency observer only reads GitHub; it does not perform those writes. See [the setup and recovery guide](/guides/pull-requests.md).

## Project lead sessions

Configure a dedicated `spec.lead.agent`, apply the project, then start the lead explicitly with `agency project lead start PROJECT`. Inspect it with `project lead show`, replace its context with `start --replace`, and stop it with `project lead stop`. The main checkout is shared with the operator and is never archived when the lead stops.

Lead credentials are bound to one project and session. Stop, replacement, removal of `spec.lead`, or a changed `lead.agent` ends the session; subsequent requests with that credential return `401`. Other configuration changes need a new session to take effect. An already-authenticated request in flight may still finish after a session ends.

Unanswered worker questions fall back to the admin when no lead is active. Inspect the board's **Needs your attention** list or `agency ticket question list --status escalated`, then answer through Agency so delivery wakes the worker. See [Project leads](/guides/project-leads.md).

## Networking

The default listener is loopback. For containers or remote clients, set a suitable `AGENCY_SERVER_ADDR`. Set `AGENCY_SERVER_ADVERTISED_URL` to the HTTP(S) endpoint workers can reach; setting the listen address alone does not establish worker connectivity. Configure the Paseo endpoint and password on the Agency server with `AGENCY_SERVER_PASEO_HOST` and `AGENCY_SERVER_PASEO_PASSWORD`.

Agency serves HTTP directly. Use an appropriate TLS reverse proxy when providing an HTTPS endpoint. Do not expose the signing key to clients; they need only a bearer token. Ctrl-C or `SIGTERM` stops the server gracefully.

## Storage and backups

SQLite holds ticket data, project definitions, attachment bytes, verifications, and durable handoff/approval/review records, lead sessions, questions, and messages. Preserve the database, the trace file and the signing key across restarts. For a straightforward consistent backup, stop the service, copy the database and any SQLite sidecar files together, then restart. Store key backups securely alongside your recovery plan.

[Ticket traces](/guides/ticket-traces.md) live in a second SQLite file, `AGENCY_SERVER_TRACE_DB_PATH` (default: the database path with `-trace.db`). Back it up with the same procedure if you want to keep the history of what Agency did. It is not needed to run Agency: stop Agency and delete the file (with its `-wal` and `-shm` files) to discard every trace. A ticket is one trace of about 150–500 spans (0.1–0.4 MB), so a project that finishes ten tickets a day adds about 2–4 MB a day; routine GitHub polls are not recorded, so an open pull request adds almost nothing. Nothing is pruned yet. Deleting the file loses the history but not the open tickets' traces: the ticket, stage and turn spans of open tickets are kept in the ticket database and appear again at the next start.

To restore, stop Agency, restore the database files at `AGENCY_SERVER_DB_PATH`, restore the signing key, and start the service. Paseo workspaces and Git repositories have their own storage and need their own backups. Agency database backups do not contain those worktrees or agent sessions.

## Recovery

| Symptom | Next step |
| --- | --- |
| `401` | Check token presence, expiry, and that issuer/server use the same signing key. |
| `403` | Check scopes, ticket identity, and current worker-session assignment. |
| Paseo authentication rejected | Set `AGENCY_SERVER_PASEO_PASSWORD` on the server. |
| Worker cannot contact Agency | Check advertised URL from inside the worker's network. |
| Unconfirmed dispatch | Agency reconciles it with Paseo; `ticket show` names it. Archive the ticket to abandon it. |
| Failed handoff | Inspect ticket error, then retry `agency ticket transition ID` as operator. |
| Accepted gate with failed wake-up | Repeat acceptance of that exact gate or use Retry wake-up. |
| Archived ticket, cleanup unavailable | Restore Paseo connectivity and repeat archive. |
| Lead credential returns `401` | Check whether the session was stopped/replaced or its configuration changed. Use the current session. |
| Worker is `awaiting_lead` | Inspect its question and the lead session; answer or escalate through Agency. |
| PR watch cannot start | Check server `gh`, read-only token permissions, repository, branch, and PR base. |
| PR ready to merge | A human merges on GitHub; Agency observes the merge and advances. |
| PR escalated | Investigate, then use `agency ticket pr resume ID` with an admin token. |
| PR polling failed | Fix GitHub connectivity/token access; polling retries with backoff and recovers automatically. |
| Agent state unknown after restart | Allow one monitor poll; inspect Paseo connectivity if it persists. |

Handoffs and gate wake-ups survive Agency restarts. Agency delivers up to eight handoffs at once (one at a time per ticket, which keeps each ticket's deliveries in order) and picks up a new one within a fraction of a second. Handoff delivery has a bounded three-attempt retry policy; approval wake-ups retry with backoff. PR watches also survive restarts. Archiving ends a watch without changing the GitHub PR. Workspace cleanup on archive is best effort and must be retried manually when needed.

## Upgrading from AWF

Agency was called AWF. An existing AWF installation keeps working with the renamed binary:

- **Tokens.** Tokens issued by AWF (issuer `awf`, audience `awf-api`) stay valid as long as the server keeps the same signing key. New tokens use issuer `agency` and audience `agency-api`.
- **Environment.** For every `AWF_*` variable whose `AGENCY_*` counterpart is unset or empty, `agency` uses the `AWF_*` value, so `AWF_SIGNING_KEY`, `AWF_SERVER_DB_PATH`, `AWF_TOKEN` and the rest still apply. A nonempty `AGENCY_*` value always wins. Rename the variables when convenient.
- **Data.** Nothing is moved. Keep pointing `AGENCY_SERVER_DB_PATH` (or `AWF_SERVER_DB_PATH`) at the existing database; the trace database is found next to it as before.
- **Projects.** Applied projects keep working. To apply a project again, change its `apiVersion` to `agency/v1`, and rename the UI tasks it runs (`board:*` became `ui:*`).
- **UI plugin.** The Paseo plugin ID changed from `awf-board` to `agency-ui`. Install it with `mise run local:ui:install`, enter the server URL and token in its settings, then remove `awf-board` in Paseo.
