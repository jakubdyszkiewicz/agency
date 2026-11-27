# Paseo, T3 Code, and Paradev as agency runtime backends

Research date: 2026-10-29. This is a documentation/source evaluation, not an integration test or an adopted architecture. A delegated evaluation and parent research inform this comparison. Linked `main` branches and public docs can change; an implementation spike should pin concrete versions.

Updated 2026-10-31 to add Paradev (formerly Superset), researched from its official documentation and repository license. Paseo/T3 findings retain their original research date.

## Recommendation

Start by evaluating Paseo through its public client SDK behind a small agency runtime adapter. Keep T3 Code as a credible alternative. Paradev is also a real orchestration candidate, particularly for host/worktree provisioning, but its explicitly early-alpha SDK and terminal-oriented agent interface make it a less direct first fit for bounded, structured review jobs. All three support programmatic orchestration and remote execution; the distinction is integration fit, not whether one is merely a GUI. This ranking is an inference from the documented interfaces, not a performance or reliability benchmark.

agency should retain ownership of projects, workflows, artifacts, review budgets, transition requests, approvals, and completion. The runtime backend should execute agent sessions and expose their results and telemetry. This separation is an architectural recommendation, not a claim that either product implements agency's acceptance rules.

## Comparison

| Requirement | Paseo | T3 Code | Paradev |
|---|---|---|---|
| Programmatic orchestration | Public TypeScript SDK for create/send/run/wait and agent/workspace handles | Outside-agent MCP interface; local `t3 thread` scripting commands | CLI, MCP, early-alpha TypeScript SDK (`@superset_sh/sdk`) |
| Review output | Documented `outputSchema`; agency must still validate the response | Durable thread/task results; verify equivalent structured-output controls in a spike | Transcript reads and hook-based wait; schema-constrained verdict API not established |
| Session identity | Stable agent IDs and host-qualified addresses, labels, follow-up prompts | Thread/run/task identities and durable orchestration state | Host/workspace/terminal identities plus native provider session resume/fork |
| Local repository context | Existing directory-backed workspaces or managed worktrees | Project folders and optional worktrees | Host-owned projects/worktrees; import existing repositories |
| Multiple machines | Direct remote daemons or SDK host registration/routing; optional Hub adds dispatch features | Multiple remote environments; beta peer delegation; existing threads remain on their execution host | Headless hosts, explicit host selection, relay access, SSH setup |
| Observability | Agent timeline history, live events, usage snapshots | Thread/run events and provider usage/history surfaces; integration coverage needs validation | Lifecycle hooks, transcript reads, host-local usage view; remote usage not aggregated |
| Fit for agency | SDK is directly aimed at embedding agent execution in another program | Rich orchestration is available, with more overlap with an application-level thread/project model | Useful fleet/worktree control; review-result and event-recovery integration needs more work |
| License | Apache-2.0, plus incorporated third-party license obligations | MIT | Elastic License 2.0 (source-available) |

Paseo's [SDK quickstart](https://paseo.sh/docs/sdk/quickstart) documents asynchronous creation, remote daemon connections, reconnecting by ID, and explicit permission/error/timeout outcomes. Its [agent API](https://paseo.sh/docs/sdk/agents) documents structured output, labels, follow-up turns, and background workspaces. The SDK requires Node.js 22+; a non-TypeScript agency server would need a bridge or another supported transport.

T3's [outside-agent documentation](https://github.com/pingdotgg/t3code/blob/main/docs/user/outside-agents.md) documents external MCP authorization and local thread start/send/show/list commands with JSON/wait support. Its [orchestration MCP design](https://github.com/pingdotgg/t3code/blob/main/docs/orchestration-v2/orchestrator-mcp-server.md) includes delegated child tasks, durable results, cancellation, and ordinary thread management. Treat this as a real alternative, not a UI-only product.

## Paradev evaluation

Paradev was formerly Superset; commands and package names still use `superset`. Its [orchestration guide](https://docs.paradev.com/orchestration) describes coordinator agents creating workspaces, launching workers, monitoring terminals, and sending follow-ups across hosts. This is genuine agent orchestration, although agency should supply its own deterministic checks and review-cycle tracking.

The [SDK getting-started guide](https://docs.paradev.com/sdk/getting-started) explicitly describes the SDK as early alpha, unsuitable for production, and potentially removable. The [SDK reference](https://docs.paradev.com/sdk/reference) exposes host discovery, host-targeted workspace creation, agent launch with model/effort overrides, and terminal creation. It does not document Paseo-style `outputSchema` plus structured verdict retrieval. That is a gap in the evaluated public surface, not proof the underlying agent cannot produce JSON.

The [CLI reference](https://docs.paradev.com/cli/cli-reference) adds `agents read`, `agents wait`, `agents explain`, and `terminals send --wait`. These provide transcript access, state waits, and follow-up delivery rather than requiring screen polling alone. A settled or idle agent can have been interrupted or require input; agency must inspect the actual outcome. For approval push, sending follow-up instructions is supported, but we still need request IDs, acknowledgments, and duplicate-message handling in the adapter.

[Headless hosts](https://docs.paradev.com/cli/host-server) have a local HTTP service and separate terminal daemon: ordinary host stop/restart can preserve terminals, whereas explicit terminal shutdown ends them. [Remote access](https://docs.paradev.com/remote-access) supports host registration, organization access, headless API-key setup, relay access, and SSH provisioning. The documented remote service is marked Pro. This is useful execution placement, not evidence of automatic task migration or durable agency job scheduling. Validate local-only operation and relay/control-plane dependencies separately.

[Agent sessions](https://docs.paradev.com/agent-sessions) support provider-native resume/fork and automatic recovery after unexpected terminal death. agency must test whether recovery can be controlled without silently consuming another review attempt. [Agent status](https://docs.paradev.com/agent-status) comes from installed hooks/wrappers; [usage analytics](https://docs.paradev.com/usage) are machine-local and do not aggregate remote hosts. Durable, replayable per-review telemetry was not established by these docs.

Default launch settings described in the [Claude guide](https://docs.paradev.com/agents/claude-code) and [Codex guide](https://docs.paradev.com/agents/codex) bypass permission prompts; Codex also bypasses its sandbox. They are configurable, but a reviewer integration must explicitly choose suitable restrictions. Worktrees separate source trees, not process privileges.

Paradev's [ELv2 license](https://github.com/ParadevAI/Paradev/blob/main/LICENSE.md) permits use/modification subject to conditions and restricts offering substantial functionality as a hosted or managed service to third parties. It is not equivalent to MIT or Apache-2.0. Internal evaluation and a future hosted agency product need separate consideration; this report does not determine whether a specific future integration falls within that restriction.

The recommendation remains Paseo first, T3 as an alternative, Paradev as a further candidate if its fleet/workspace interface is attractive enough to justify the integration gaps. Before adopting Paradev, prove structured result collection, precise commit execution, controllable recovery, replayable telemetry, and the local/remote deployment boundary. No Paradev installation or live orchestration tests were performed.

## Multi-machine implications

Start with agency and one runtime daemon on the same host. Later, agency can select another host and connect to its execution backend. Repositories, toolchains, dependencies, and credentials must exist on the selected execution machine. Remote access by itself does not supply repository synchronization, workspace locking, or agency's scheduling policy.

Paseo documents [SSH, relay, and direct connectivity](https://paseo.sh/docs/connectivity). SSH transport expects an already-running remote daemon. Its optional [Hub daemon integration](https://paseo.sh/docs/hub/daemons) adds execution dispatch/recovery, but offline dispatch fails rather than being queued. Hub is not required for a direct-daemon agency integration and would introduce another workflow authority to coordinate.

Its [connected-host API](https://paseo.sh/docs/sdk/reference#clienthosts) exposes host registration and destination-scoped clients with host-local paths and IDs. This gives agency a useful single-host-to-multiple-host progression without relying on Hub; routing is one hop and disconnected mutations still require outcome reconciliation.

T3 documents [remote environments](https://github.com/pingdotgg/t3code/blob/main/docs/user/remote-access.md), including SSH provisioning and forwarding. Its resource-based placement selects a host for new work; existing threads stay where they started. Do not infer transparent session migration from a unified remote interface.

The delegated source review also identified real server-to-server peer delegation, currently beta-gated, in [T3 remote internals](https://github.com/pingdotgg/t3code/blob/main/docs/internals/remote.md). Validate availability in a pinned release before depending on it. T3's [event-store/outbox architecture](https://github.com/pingdotgg/t3code/blob/main/docs/internals/overview.md) is useful research for agency's durable transition model even if T3 is not selected as the backend.

## Correctness gaps agency must own

- **Commit identity:** create repository snapshots/worktrees at the submitted SHA, or coordinate exclusive use of the worker directory. Neither selecting a directory nor creating an agent establishes the snapshot agency intends to approve.
- **Read-only review:** configure provider permissions and execution isolation. A prompt asking the reviewer not to edit is insufficient. Paseo's [provider options](https://paseo.sh/docs/sdk/provider-options) expose relevant controls but explicitly do not create a host security boundary.
- **Crash recovery:** distinguish client disconnection, daemon restart, and provider failure. Paseo's [lifecycle documentation](https://github.com/getpaseo/paseo/blob/main/docs/agent-lifecycle.md) describes best-effort automatic continuation after daemon restart, with no exactly-once guarantee. For reviewer jobs, investigate disabling `agents.resumeOnStartup` and letting agency reconcile bounded attempts.
- **Event recovery:** persist runtime IDs and telemetry cursors. Paseo's [events documentation](https://paseo.sh/docs/sdk/events) says live reconnect does not replay missed events; clients must fetch history and reconcile sequence/epoch cursors. A disconnected observer must not accidentally treat missing events as success.
- **Human and runtime permissions:** an agent waiting for a tool permission is different from a workflow waiting for human acceptance. Map these to separate agency statuses.
- **Success:** a completed agent turn is not an accepted artifact. Validate the structured verdict, review scope, artifact revision, workflow applicability, and review budget before transitioning.
- **Command checks:** `mise run test:unit` should be a supervised process with logs, exit status, timeout, and commit attribution. Do not delegate the decision to run it to a reviewer prompt.

## Integration approach

Prefer a service/SDK integration before copying or forking provider adapters. agency would persist a mapping from its check attempt to host, workspace, runtime agent/thread, and turn IDs. One agency adapter could support create, send, inspect, wait/observe, cancel, and read-history operations. Capability differences should remain visible rather than being silently approximated.

Direct official runtime adapters remain an alternative if the service adds more operational complexity than it removes. That choice trades a daemon dependency for maintaining provider-specific launch, permissions, session recovery, and event translation ourselves.

Use is subject to the projects' licenses: [Paseo](https://github.com/getpaseo/paseo/blob/main/LICENSE), [T3 Code](https://github.com/pingdotgg/t3code/blob/main/LICENSE). Neither project's software license determines the upstream model-provider subscription terms. This evaluation makes no new authentication-policy determination.

## Proof-of-concept acceptance tests

1. Run one Opus design review and one Codex implementation review with an explicit result schema and read-only repository access.
2. Run the unit-test command and both review/fix-verification turns in local and isolated-checkout modes; confirm exact commit attribution.
3. Disconnect agency, allow a review to finish, reconnect, and recover its result/history without rerunning it.
4. Restart the daemon during review; ensure agency detects ambiguity, respects review budgets, and does not accept duplicate or stale results.
5. Lose the creation response and retry; establish idempotent dispatch or a reliable reconciliation path before launching a second agent.
6. Repeat on a second machine, including offline host, missing repository, missing toolchain, and expired runtime authorization cases.
7. Exercise reviewer permission requests and human acceptance separately; neither may be mistaken for completion.

No runtime integration or live fault-injection tests were performed for this evaluation.
