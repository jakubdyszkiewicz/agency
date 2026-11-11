# Operations

## Persistent Linux installation

With a running systemd user manager and a local Paseo CLI and daemon:

```sh
mise install
mise run board:install
mise run local:install
mise run local:board:install
export AWF_TOKEN="$(cat "${XDG_CONFIG_HOME:-$HOME/.config}/awf/admin-token")"
awf --help
```

Add `~/.local/bin` to PATH. The installation stores the database in `~/.local/share/awf/awf.db`, and the signing key and token in `~/.config/awf`. It does not import the development database. XDG overrides are supported; see [environment variables](environment.md).

Rerun the installation tasks after updating AWF. They restart the service and reload the board. Set `PASEO_BIN_DIR` if Paseo or Node is outside the task's PATH. Board installation stops if an existing plugin belongs to another directory. Removing a Paseo plugin also deletes its saved settings; record needed settings first.

```sh
systemctl --user status awf
journalctl --user -u awf
systemctl --user restart awf
```

Edit `~/.config/awf/server.env` to set optional daemon settings, then restart. To start the user service at boot and keep it after logout, enable lingering with `loginctl enable-linger "$USER"`; system authorization may be needed. Paseo has its own lifecycle and must also be running.

## Board connection

Enter the AWF server URL and an admin token in the Paseo board's connection settings. Paseo stores the token in host plugin settings. Protect access to those settings. The board and CLI talk to the same server; select a URL reachable from the board's host environment.

## Credentials

Every API request uses `Authorization: Bearer TOKEN`. The signing key must be at least 32 bytes. Keep it private: possession allows offline issuance of admin credentials.

```sh
export AWF_TOKEN="$(awf token issue --name operator)"
# Restricted read-only token:
awf token issue --name observer --scope 'projects:read tickets:read'
```

Admin scopes are `projects:read`, `projects:manage`, `tickets:read`, `tickets:manage`, `workers:manage`, and `guards:approve`. Tokens expire one year after issuance. For the local installer, delete the admin-token file and rerun `local:install` to issue a replacement. There is no per-admin-token revocation command; changing the signing key invalidates credentials signed by the old key.

Ticket-agent tokens are scoped to a ticket and active session. They cannot apply projects, claim workers, or approve gates. The server and Paseo should run on a trusted host: launch commands include scoped worker tokens, which may be visible to local processes allowed to inspect process arguments.

## GitHub access for PR stages

Install `gh` on the AWF server (included in the AWF Docker image). Set `AWF_SERVER_GITHUB_TOKEN` to a repository-limited read-only token. For the persistent service, add it to `~/.config/awf/server.env` and restart AWF. `AWF_SERVER_GITHUB_POLL_INTERVAL` defaults to `60s`, with a supported range of `15s`–`15m`.

The agent's environment needs a separate bot credential for Git pushes, PR creation, comments, and workflow reruns. Configure branch protection to require approval and prevent that bot from merging or bypassing base-branch rules. The AWF observer only reads GitHub; it does not perform those writes. See [the setup and recovery guide](pull-requests.md).

## Project lead sessions

Configure a dedicated `spec.lead.agent`, apply the project, then start the lead explicitly with `awf project lead start PROJECT`. Inspect it with `project lead show`, replace its context with `start --replace`, and stop it with `project lead stop`. The main checkout is shared with the operator and is never archived when the lead stops.

Lead credentials are bound to one project and session. Stop, replacement, removal of `spec.lead`, or a changed `lead.agent` ends the session; subsequent requests with that credential return `401`. Other configuration changes need a new session to take effect. An already-authenticated request in flight may still finish after a session ends.

Unanswered worker questions fall back to the admin when no lead is active. Inspect the board's **Needs your attention** list or `awf ticket question list --status escalated`, then answer through AWF so delivery wakes the worker. See [Project leads](project-leads.md).

## Networking

The default listener is loopback. For containers or remote clients, set a suitable `AWF_SERVER_ADDR`. Set `AWF_SERVER_ADVERTISED_URL` to the HTTP(S) endpoint workers can reach; setting the listen address alone does not establish worker connectivity. Configure the Paseo endpoint and password on the AWF server with `AWF_SERVER_PASEO_HOST` and `AWF_SERVER_PASEO_PASSWORD`.

AWF serves HTTP directly. Use an appropriate TLS reverse proxy when providing an HTTPS endpoint. Do not expose the signing key to clients; they need only a bearer token.

## Storage and backups

SQLite holds ticket data, project definitions, attachment bytes, verifications, and durable handoff/approval/review records, lead sessions, questions, and messages. Preserve the database and signing key across restarts. For a straightforward consistent backup, stop the service, copy the database and any SQLite sidecar files together, then restart. Store key backups securely alongside your recovery plan.

To restore, stop AWF, restore the database files at `AWF_SERVER_DB_PATH`, restore the signing key, and start the service. Paseo workspaces and Git repositories have their own storage and need their own backups. AWF database backups do not contain those worktrees or agent sessions.

## Recovery

| Symptom | Next step |
| --- | --- |
| `401` | Check token presence, expiry, and that issuer/server use the same signing key. |
| `403` | Check scopes, ticket identity, and current worker-session assignment. |
| Paseo authentication rejected | Set `AWF_SERVER_PASEO_PASSWORD` on the server. |
| Worker cannot contact AWF | Check advertised URL from inside the worker's network. |
| Unconfirmed dispatch | Inspect the reported dispatch/workspace in Paseo before retrying. |
| Failed handoff | Inspect ticket error, then retry `awf ticket transition ID` as operator. |
| Accepted gate with failed wake-up | Repeat acceptance of that exact gate or use Retry wake-up. |
| Archived ticket, cleanup unavailable | Restore Paseo connectivity and repeat archive. |
| Lead credential returns `401` | Check whether the session was stopped/replaced or its configuration changed. Use the current session. |
| Worker is `awaiting_lead` | Inspect its question and the lead session; answer or escalate through AWF. |
| PR watch cannot start | Check server `gh`, read-only token permissions, repository, branch, and PR base. |
| PR ready to merge | A human merges on GitHub; AWF observes the merge and advances. |
| PR escalated | Investigate, then use `awf ticket pr resume ID` with an admin token. |
| PR polling failed | Fix GitHub connectivity/token access; polling retries with backoff and recovers automatically. |
| Agent state unknown after restart | Allow one monitor poll; inspect Paseo connectivity if it persists. |

Handoffs and gate wake-ups survive AWF restarts. Handoff delivery has a bounded three-attempt retry policy; approval wake-ups retry with backoff. PR watches also survive restarts. Archiving ends a watch without changing the GitHub PR. Workspace cleanup on archive is best effort and must be retried manually when needed.
