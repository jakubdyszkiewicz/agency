# Agent and admin identity design

Status: proposed. This document describes the intended authorization model and an implementation plan; the current server has no API authentication. Existing claim and transition conflict checks are not authentication. Decisions marked open must be resolved before the affected implementation is enabled.

## Goals and boundaries

Agency is the authority for API access. It authenticates callers using signed JWT access tokens and authorizes each operation against the caller's role, scopes, and current resource state. There are three roles:

- **Admin:** can perform any action across projects, including using the board and approving existing human gates.
- **Project lead:** an agent that manages workers and tickets in explicitly authorized projects. Agency issues a project-lead credential when an admin starts the lead (see [project-lead-design.md](project-lead-design.md)); the lead session is the credential's session binding. See [project-lead-design.md](project-lead-design.md) for the lead design.
- **Project agent:** an agent authorized to work as a particular named agent on one ticket. Two named agents on the same ticket have distinct identities and cannot submit work as each other.

A role is not a claim that the caller is human or automated. We do not need a `principal_type` claim. For existing human gates, possession of a valid admin credential with `guards:approve` is the accepted authority to approve; Agency does not separately verify that a human performed the action.

This design protects the Agency API. It does not by itself isolate agent workspaces, repository credentials, the Paseo daemon, the database, or the server host. Agent names are stable identities by design: deleting and recreating a named agent with the same name restores the same identity.

## JWT identity

Use signed bearer access tokens. The server validates signature, an explicitly configured algorithm, issuer, audience, expiration, and any not-before time; reject unsigned tokens and algorithm/key confusion. Issue long-lived tokens (one year) with a unique `jti`. Token refresh and signing-key rotation are out of scope for now. Signing keys and tokens are secrets; do not log them. JWT contents are readable and must not contain secrets.

The subject is a structured string scoped to the issuer:

| Role | Subject | Example |
| --- | --- | --- |
| Admin | `admin/{admin-name}` | `admin/alice` |
| Project lead | `project/{project}/lead/{agent-name}` | `project/website/lead/coordinator` |
| Project agent | `project/{project}/ticket/{ticket-id}/agent/{agent-name}` | `project/website/ticket/123/agent/implementer` |

Each variable segment is UTF-8 encoded with percent-encoding outside the URI unreserved set, including `/` and `%`. Require valid UTF-8, uppercase hexadecimal escapes, no unnecessary escapes, nonempty segments, and canonical positive decimal ticket IDs. Parse exactly the expected number of segments and reject malformed, noncanonical, or role-incompatible subjects. A single well-tested encoder and parser must be used everywhere; no prefix matching. The project identifier must use the same canonical value as the stored project key. If project names are reused, their subjects are reused too; deployments must account for this when granting credentials and retaining audit records.

A ticket-agent subject identifies the named assignment across replacement sessions, not an individual JWT or runtime session. No new principal table is required solely to map these subjects. Current memberships and authorization lifecycle state still need durable storage. Do not use the subject string as proof of a caller's identity without validating its token.

Illustrative payloads (standard time and issuer claims omitted):

```json
{"sub":"admin/alice","role":"admin","scope":"projects:manage tickets:manage workers:manage guards:approve"}
{"sub":"project/website/lead/coordinator","role":"project_lead","scope":"projects:read tickets:read tickets:manage workers:manage"}
{"sub":"project/website/ticket/123/agent/implementer","role":"project_agent","scope":"ticket:read ticket:transition attachments:read attachments:write"}
{"sub":"project/website/ticket/123/agent/designer","role":"project_agent","scope":"ticket:read ticket:transition attachments:read attachments:write"}
```

These are examples, not complete grants. `scope` is a space-separated set of permissions. A scope is an upper bound: the role, subject, current project membership, ticket state, and resource ownership must also permit the action. Unknown roles, scopes, and subject forms are rejected. Admin tokens must explicitly contain the scope required for each action; the admin role does not bypass scope checks. Full-access admin tokens enumerate all granted scopes, while narrower tokens can be issued for specific uses. New scopes are not silently granted to existing tokens. Do not assume `projects:manage` implies `projects:read` or `tickets:manage` implies `tickets:read`.

The existing ticket agent `agent_id` is a Paseo runtime ID, stored with runtime and host; it is not currently an authenticated identity. Agency dispatch IDs are stored separately, and handoffs can reuse a session. Neither a dispatch ID nor a caller-supplied runtime ID authenticates the caller. The implementation must bind each token to server-controlled session or credential lifecycle state, checked on every relevant request. The exact binding is an implementation choice.

## Scopes and API policy

| Scope | Intended permission |
| --- | --- |
| `projects:read` | Read authorized project configuration. |
| `projects:manage` | Create or change project configuration. |
| `tickets:read` | Read tickets across authorized projects. |
| `tickets:manage` | Create and manage tickets across authorized projects, subject to workflow and guard checks. |
| `workers:manage` | Manage workers, including dispatch and handoff, in authorized projects. |
| `guards:approve` | Approve a gate when its policy permits the principal. Initially reserved for admins. |
| `ticket:read` | Read the ticket in the agent subject and the context needed for its work. |
| `ticket:transition` | Request a permitted transition on that ticket as the named agent. |
| `ticket:review` | Take part in the review of that ticket: findings, replies and review submission. The role (stage agent or reviewer) is derived from the named agent and the applied workflow on each request. |
| `attachments:read` | Read attachments on the assigned ticket. |
| `attachments:write` | Add or modify permitted attachments on the assigned ticket, subject to ownership. |

Initial API mapping, to be reflected in the OpenAPI contract before implementation:

| Operation | Required authorization |
| --- | --- |
| `getBoard` | Admin (or, once implemented, project lead) with read grants; filter projects and tickets to those authorized. Ticket agents use the ticket endpoint. |
| `applyProject` | Admin + `projects:manage`. |
| `getProject` | Admin (or, once implemented, lead) + `projects:read` for that project. |
| `createTicket`, `deleteTicket`, `archiveTicket` | Admin or project lead + `tickets:manage` for the target project. Resolve the ticket's project server-side for existing tickets. |
| `getTicket` | Admin (or, once implemented, lead) + `tickets:read` for the project, or assigned agent + `ticket:read`. The ticket carries `stage_verification`, the verification of its current stage only: a worker never reads the project configuration (`getProject`) or other stages. |
| `acceptTicket` | Admin + `guards:approve`, subject to gate policy. The admin credential is sufficient authority for the existing human gate. |
| `launchDispatch`, `beginDispatch`, `updateDispatch`, `claimTicket` | Admin (or, once implemented, lead) + `workers:manage`, subject to ticket and dispatch state. Runtime bootstrap and internal server calls must use a separately designed trusted mechanism; do not give ticket agents a general worker-management grant. |
| `transitionTicket` | Admin (or, once implemented, lead) + `tickets:manage`, or the active named agent + `ticket:transition`; workflow and guard checks still apply. |
| `listVerifications` | Admin + `tickets:read`, or the project lead + `tickets:read` for its own project (other projects are not found), or assigned agent + `ticket:read`. |
| `listReviews`, `getReview` | Admin + `tickets:read`, or assigned agent + `ticket:read`. |
| `createFinding`, `updateFinding`, `deleteFinding`, `submitReview` | Assigned agent + `ticket:review` and the reviewer role. Admins are denied. |
| `replyToFinding` | Assigned agent + `ticket:review`; the stage agent may reply fixed, disputed or comment, the reviewer resolved, reopened or comment. Admins are denied. |
| `decideFinding` | Admin + `guards:approve`. Agents are denied. |
| `submitRetro` | Admin + `tickets:manage`, or the active named agent + `ticket:transition`. Also a released stage agent session that Agency asked for a retro, with `ticket:transition`, until the ticket is archived (the only operation a released session may call). Leads and agents of other tickets or sessions that were not asked are denied. |
| `requestRetros` | Admin + `tickets:manage` only; leads and agents are denied. |
| `listProjectRetros` | Admin + `tickets:read`, or the project lead + `tickets:read` for its own project (other projects are not found). Ticket agents are denied. |
| `listRetros` | Admin + `tickets:read`, or the project lead + `tickets:read` for its own project (other projects are not found). Ticket agents are denied. |
| `listAttachments`, `getAttachment` | Admin (or, once implemented, lead) with project ticket read access, or assigned agent + `attachments:read`. |
| `uploadAttachment`, `deleteAttachment` | Admin (or, once implemented, lead) with project ticket management access, or assigned agent + `attachments:write` and ownership checks. |

The mapping is a proposed minimum, not a substitute for checking every handler and non-API entry point. In particular, establish semantics for unprojected tickets, project creation, admin reads, and attachment ownership before shipping; breaking changes are acceptable and no migration is required; default-deny until explicitly supported. Do not allow a client to move a ticket into an unauthorized project. Project configuration may contain prompts or other sensitive context; return only data the principal is allowed to see.

For agent transitions, derive the actor from authenticated identity and a trusted session binding. Remove the caller-selectable `agent_id` from the API or require it to match the binding; an omitted field must never bypass checks. The server must check the active assignment and workflow state transactionally with the mutation, so handoff or revocation cannot race authorization. Persist the authenticated actor as the owner of agent-created work and audit sensitive mutations. Attachment ownership requires a schema if current records lack an owner; no historical-data migration is required. Repository changes outside Agency's API are outside this ownership enforcement.

## Issuance, revocation, and delivery

- Agency needs a trusted signing-key configuration and a secure first-admin bootstrap. The operator supplies the signing key to the Agency server and can use the Agency binary with that key to issue admin tokens offline. The CLI and board present an issued admin token; browser storage and CSRF handling depend on the chosen transport and must be designed during implementation. Do not bundle an admin token into the board or expose it to agents. Protect the signing key: possession permits issuing tokens, including full-admin tokens.
- Project lead membership, credential issuance, and authorization are deferred. Lead subjects and scopes reserve the intended model but must not grant access until that work is implemented.
- Agency issues ticket-agent credentials with only the allowed scopes and delivers them in the environment when Paseo starts the agent. Bind each credential to the correct runtime session. Design claim, handoff, existing-session reuse, retry, and restart flows together: a bootstrap credential must not allow selecting another identity, and each recipient must receive only its own credential. Environment delivery exposes the credential to processes that can read that environment; account for the runtime isolation boundary. The server sends launch environments over the daemon's WebSocket protocol, so credentials no longer appear in a local process's command line. Avoid credentials in prompts, labels, and logs.
- Check server-side lifecycle state on requests so ending or replacing a session, revoking an assignment, or handing off makes its credential unusable immediately. Tokens are long-lived; refresh and key rotation are out of scope. Session lifecycle checks must reject stale agent credentials independently of expiration.
- Require TLS on untrusted networks, including the agent-to-Agency path. Return `401` for missing or invalid credentials and `403` for insufficient permission; choose a consistent `404` policy where resource existence should be hidden. Avoid leaking credentials or unauthorized resources in errors and logs.

## Implementation plan

1. **Design the concrete credential lifecycle.** Implement operator-provided signing keys and offline admin token issuance; choose CLI and board token handling, secure environment delivery, and session binding and revocation through handoff and restart. Resolve the open API policy cases above and deployment TLS. Project leads are deferred. Breaking changes are acceptable; no migration or compatibility with existing installations is required. Deny unauthenticated API access by default.
2. **Update the API contract first.** Add bearer security, errors, and any membership, login, credential, ownership, or actor changes to `openapi/openapi.yaml`. Run `mise run generate` and include generated Go and board clients. Define CLI configuration and update generated CLI docs when commands or flags change.
3. **Implement identity and authorization.** Add token verification and canonical subject parsing, session and revocation state, centralized scope and role policy, and audit records. Apply checks to every server entry point, including filtered board queries and attachment paths. Move actor and ownership checks into the same transactional boundary as writes. No migration of existing data is required.
4. **Integrate clients and runtime.** Implement the selected admin/UI and CLI authentication flows. Deliver agent credentials securely during launch and handoff, including reactivation and server restart. Remove trust in caller-provided identities and update agent instructions without exposing credentials.
5. **Verify and document.** Test token validation, canonical parsing, role/scope/resource combinations, cross-project and cross-agent denial, board filtering, attachment ownership, revocation and handoff races, and guard approvals. Extend `integration/` for server/CLI contracts and real mock-provider lifecycle, including restart, credential delivery, and stale-session denial. Run appropriate `mise` checks and tests, including Docker integration and board tests where affected. Update operator documentation for bootstrap, TLS, recovery, and the admin credential authority for gate approvals.
