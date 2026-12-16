---
title: Run Agency in production
linkTitle: Run Agency in production
weight: 2
aliases:
  - /guides/running-agency/
---

How to run a persistent Agency server next to Paseo, keep its credentials and data safe, and recover when something breaks. Every setting is listed under [environment variables](/reference/environment.md).

## Install and run

Install the host CLI with `mise install` and `mise run local:install`, and the [Agency UI](/features/agency-ui.md) with `mise run ui:install` and `mise run local:ui:install`. For a server on the same Linux host as Paseo, build the repository's Dockerfile (BuildKit, which Compose uses) or use the release image from [Installation](/installation.md), with host networking:

```yaml
services:
  agency:
    build: /path/to/agency
    network_mode: host
    env_file: /path/to/private/agency-server.env   # holds AGENCY_SIGNING_KEY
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

The build context leaves out `.git`, so an image built this way reports `agency dev (commit unknown, built unknown)` from `agency version`. To record them, pass `--build-arg AGENCY_COMMIT="$(git rev-parse HEAD)"` and `--build-arg AGENCY_DATE="$(git log -1 --format=%cI)"` to `docker compose build` (`AGENCY_VERSION` sets the version, `dev` by default), or set them under `build.args`. Start it with `docker compose up -d --build agency`; Paseo must be running too. Mount a rotating token's **directory**, not the file, so atomic replacement is visible in the container. The server does not serve this documentation.

## Credentials

Every API request uses `Authorization: Bearer TOKEN`. The signing key (at least 32 bytes) signs every token and, with the database, must be preserved; whoever holds it can issue admin tokens offline.

```sh
export AGENCY_TOKEN="$(agency token issue --name operator)"
agency token issue --name observer --scope 'projects:read tickets:read'   # read-only
```

Admin scopes are `projects:read`, `projects:manage`, `tickets:read`, `tickets:manage`, `workers:manage` and `guards:approve`. Tokens expire after one year; issue a new one with the same key. There is no per-token revocation: changing the signing key invalidates everything signed by the old key. Agent tokens are bound to a ticket and its active session, and lead tokens to a project and session; neither can apply projects, approve gates or claim workers.

Run the server and Paseo on a trusted host: launch commands carry scoped worker tokens, which local processes may see in process arguments.

## GitHub access

[Pull request babysitting](/features/pull-requests.md) needs `gh` on the server (the Docker image has it) and a repository-limited, read-only `AGENCY_SERVER_GITHUB_TOKEN`, or `AGENCY_SERVER_GITHUB_TOKEN_FILE`, which is re-read for each `gh` command so it can rotate. The agent's own bot credential, for pushes and comments, is configured in its environment, not on the server. `AGENCY_SERVER_GITHUB_POLL_INTERVAL` defaults to `60s` (at most `15m`).

## Networking

The default listener is loopback. For containers or remote clients set `AGENCY_SERVER_ADDR`, and set `AGENCY_SERVER_ADVERTISED_URL` to the HTTP(S) address workers can reach from inside their network; the listen address alone does not make workers connect. Point the server at Paseo with `AGENCY_SERVER_PASEO_HOST` and `AGENCY_SERVER_PASEO_PASSWORD`. Agency serves HTTP only: put a TLS reverse proxy in front for HTTPS, and never expose the signing key to clients. `SIGTERM` or Ctrl-C stops it gracefully.

## Storage and backups

SQLite holds projects, tickets, attachments, verification, handoff, approval and review records, lead sessions, questions and messages. Preserve the database, the signing key and, if you want the history, the [trace](/features/ticket-traces.md) file (`AGENCY_SERVER_TRACE_DB_PATH`, default the database path with `-trace.db`).

- **Backup.** Stop the service, copy the database and its SQLite sidecar files together, restart. Store key backups securely.
- **Restore.** Stop Agency, restore the files at `AGENCY_SERVER_DB_PATH` and the key, start it.
- **Trace file.** Not needed to run Agency; delete it (with `-wal` and `-shm`) while stopped to discard traces. About 2–4 MB a day at ten finished tickets a day; nothing is pruned.
- Paseo workspaces and Git repositories have their own storage and backups; Agency's database holds neither worktrees nor sessions.

## Dispatch, claim and clean up

- **Base branch.** Dispatch runs `git fetch origin` in the project's repository before creating the worktree; it only updates remote-tracking refs. A `--base` branch on `origin` starts from the fresh `origin/` ref, an explicit remote ref from that ref, a tag or commit from itself, and a local-only branch from the local branch. If the fetch fails, dispatch continues from the local ref with a warning. Reviews use the stored start commit as their merge base.
- **Unconfirmed dispatch.** If the launch's outcome is unknown (a Paseo error, a restart mid-dispatch), the ticket stays reserved, shows `failed` with a reason naming the dispatch, and `ticket dispatch` returns `409`. Agency reconciles it with Paseo in the background: one agent found, it is assigned; none after five minutes, the dispatch is abandoned and its workspace archived; several or Paseo unreachable, it retries with backoff. Archive the ticket to give up.
- **Manual claim.** `agency ticket claim ID` links an agent you started yourself (admin with `workers:manage`; `--handoff` replaces another association).
- **Archive and delete.** Archiving keeps history, stops transitions and queued deliveries, and archives the Paseo workspace and its agents. If Paseo is unavailable the ticket stays archived; repeat `archive` to retry cleanup. Paseo (0.19 and later) keeps a worktree that has uncommitted changes: the receipt reports `directory_left_behind` and Agency never forces removal, so commit or discard the changes and remove the directory yourself. Archive may return `409` while a dispatch, check or handoff is in flight or [retros](/features/retros.md) are collected. Deleting removes the ticket permanently; IDs are never reused. Archive first to stop agents.

## Recovery

| Symptom | Next step |
| --- | --- |
| `401` | Check the token's presence and expiry, and that issuer and server share the signing key. |
| `403` | Check scopes, ticket identity and the worker's current session assignment. |
| Paseo authentication rejected | Set `AGENCY_SERVER_PASEO_PASSWORD`. |
| Worker cannot reach Agency | Check the advertised URL from inside the worker's network. |
| Unconfirmed dispatch | Wait for reconciliation, or archive the ticket. |
| Failed handoff | Read the ticket error, then run `agency ticket transition ID` as admin; it retries delivery without repeating checks. |
| Accepted gate, failed wake-up | Repeat acceptance of that gate or use **Retry wake-up**. |
| Archived, cleanup unavailable | Restore Paseo connectivity and repeat archive. |
| Lead token returns `401` | The session was stopped or replaced, or its configuration changed. |
| Worker `awaiting_lead` | Inspect its question and the lead; answer or escalate through Agency. |
| PR watch cannot start | Check server `gh`, token permissions, repository, branch and PR base. |
| PR escalated | Investigate, then `agency ticket pr resume ID` with an admin token. |
| PR polling failed | Fix GitHub connectivity or the token; polling retries with backoff. |
| Agent state unknown after restart | Allow one monitor poll; check Paseo connectivity if it persists. |

Handoffs, gate wake-ups and PR watches survive restarts. Agency delivers up to eight handoffs at once (one at a time per ticket), retries a handoff delivery three times and approval wake-ups with backoff.
