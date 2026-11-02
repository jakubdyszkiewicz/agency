# Per-worker sandboxing with Paseo

Research and prototype date: 2026-11-02. The Git lifecycle prototype was tested.

A subsequent container prototype became the separate Go-based `agency-sandbox`
tool. It uses Dev Containers, a private Git checkout at the host workspace path,
and a Codex provider that runs inside the container. Worker tools are injected
as a local Feature; project tools are installed with mise. GitHub CLI credentials
are available to workers for HTTPS pushes and pull requests. Terminal routing
and automatic merge-back remain unresolved. Docker workers have direct outbound
network access; the restricted-network design below is historical. Copied Codex
credentials can encounter refresh-token rotation conflicts between workers.

The original Git-only example and the research below record the earlier work.

## Architecture

Keep the existing Paseo daemon as the single app-visible host. Run each worker's
agent harness and terminals inside a container with private Git metadata and
restricted networking. A microVM could later replace the container behind the
same execution interface. Moving every worker into its own Paseo daemon would
introduce host registration/routing; it is unnecessary for this design.

Register a separate provider, preserving ordinary host execution:

```json
{
  "agents": {
    "providers": {
      "codex-container": {
        "extends": "codex",
        "label": "Codex (Container)",
        "command": ["/opt/worker-sandbox/codex"]
      }
    }
  }
}
```

Paseo's [custom provider guide](https://paseo.sh/docs/custom-providers) documents
command overrides and profiles. The trusted launcher would identify the worker
container, forward arguments and selected environment, and relay protocol traffic.
Cancellation, process exit, resume, authentication, and persistent session files
need testing. No wrapper has been implemented in this spike.

| Harness | Paseo integration | Proposed container connection |
| --- | --- | --- |
| Codex | App-server over stdio | Attached process or `docker exec -i`, no TTY |
| Claude | Agent SDK launches CLI with piped stdio and command override | Similar stdio wrapper, accounting for SDK callbacks and session files |
| OpenCode | HTTP server and event stream | Per-sandbox server with controlled host connectivity |

Claude's launcher is in
[`claude/query.ts`](https://github.com/getpaseo/paseo/blob/3e3a707f5a40c2e09536e0c167ea4417fca1c1d9/packages/server/src/server/agent/providers/claude/query.ts).
OpenCode's [server manager](https://github.com/getpaseo/paseo/blob/3e3a707f5a40c2e09536e0c167ea4417fca1c1d9/packages/server/src/server/agent/providers/opencode/server-manager.ts)
assumes a host-loopback endpoint. A launch override alone does not bridge the
container network namespace; use a tunnel/proxy or host-only port mapping. Its
upstream v2 implementation has an [external server URL/password option](https://github.com/getpaseo/paseo/blob/3e3a707f5a40c2e09536e0c167ea4417fca1c1d9/packages/server/src/server/agent/providers/opencode/v2/external-server.ts).
Check support and implementation selection on the deployed build. Do not share
one OpenCode server across isolated workers.

## Host-visible files with independent Git metadata

Linked worktrees share objects, branches, configuration, and hooks. For example:

```text
/dev/projects/awf/.git/worktrees/abc-123/
    HEAD, index, commondir, gitdir
/dev/worktrees/awf/abc-123/.git
    gitdir: /dev/projects/awf/.git/worktrees/abc-123
```

`commondir` points to shared metadata; `gitdir` points back to the worktree's
`.git` file. Mounting only source files breaks these pointers. Mounting shared
metadata writable exposes shared Git state. See [Git repository layout](https://git-scm.com/docs/gitrepository-layout).

The prototype keeps one source directory on the host and replaces its Git
metadata. That same directory can later be bind-mounted into the container:

```text
Host: managed workspace directory       Container: /workspace (proposed)
      source files                 <->            same source files
      private .git/                <->            same private Git metadata
```

No second working directory or file synchronization is needed. Paseo and the
agent see the same files, index, branches, and commits. The Git swap is working;
the bind mount and container execution are not implemented yet.

### Setup

The [example scripts](examples/independent-checkout/README.md) snapshot the live
Tergeo experiment, including its machine-specific paths.

1. Paseo creates a normal managed worktree and task branch.
2. `setup.mjs` reads `PASEO_WORKTREE_PATH`, `PASEO_BRANCH_NAME`, and
   `PASEO_SOURCE_CHECKOUT_PATH` (falling back to `PASEO_ROOT_PATH`).
3. `swap.mjs` checks project identity and refuses tracked modifications or staged
   changes. Untracked and ignored files can remain.
4. It creates a temporary metadata-only clone with `--no-local --no-checkout`,
   selects the worker's branch and commit, and initializes the index.
5. It copies Paseo's Git-directory metadata and records the original registration
   in `.git/tergeo-independent-checkout.json`.
6. It replaces the pointer with the private `.git` directory. Source files stay
   in place; the original repository's registration deliberately remains.

`--no-local` avoids shared object hardlinks and alternates. The original origin
URL is retained when present; other remotes, repository-local identity,
credentials, hooks, and arbitrary local configuration are not copied. Repeated
setup recognizes a converted checkout. Worker commits do not advance the source
task branch, and source branch updates do not propagate to the worker.

### Teardown and archive

Plain `git worktree remove` rejects the swapped checkout because `.git` is a
directory rather than the registered pointer file. Without restoration, the
installed Paseo marked the workspace archived but refused disk cleanup with
`Refusing to delete non-Paseo worktree`.

Teardown runs before the final deletion checks. `restore.mjs` validates the
original registration beneath Tergeo's `.git/worktrees` and its back-pointer to
the workspace. It moves private metadata into a temporary directory inside the
workspace and restores the original `.git` pointer. Paseo then recognizes and
deletes both the directory and registration. Private objects remain available
until that directory deletion.

Restoration is for deletion, not merging: the original branch/index still
represent the initial state. Export worker commits before archive. Private clone
commits disappear with the directory unless fetched or pushed elsewhere.

Use one workspace record per clone. The inspected archive flow invokes teardown
before checking other active references to the directory; restoration could
otherwise disrupt an active worker sharing that directory.

## Existing Git UI behavior

Upstream implementation was inspected at
[`3e3a707f5a40c2e09536e0c167ea4417fca1c1d9`](https://github.com/getpaseo/paseo/tree/3e3a707f5a40c2e09536e0c167ea4417fca1c1d9).
This snapshot is distinct from the installed 0.14.0 build used for live tests.

**Update from main** calls `mergeFromBase`: clean checkout required by default,
then `git merge <selected-ref>`. It does not fetch as part of the operation;
Paseo separately runs background `git fetch origin --prune`. A stored fully
qualified base ref is used exactly. For unqualified `main`, it chooses the only
available local/remote ref, or compares commits unique to each when both exist.
`origin/main` wins when its unique count is larger; local `main` wins otherwise,
including ties and some divergent histories. This operation does not need a
linked worktree, but seeing the original repository's local main requires an
explicit fetch into a private clone.

**Merge locally** calls `mergeToBase`: find a checkout of the local base branch
and merge/squash the task branch there. Without another checkout, it switches
branches in the current checkout and restores the original branch afterward.
After the swap this targets the clone's base, not the original repository. A
future host operation should fetch worker commits into a temporary integration
ref in the original repository, then merge/squash there. The worker needs no
write access to the original repository.

Sources: [`checkout-git.ts`](https://github.com/getpaseo/paseo/blob/3e3a707f5a40c2e09536e0c167ea4417fca1c1d9/packages/server/src/utils/checkout-git.ts),
[`workspace-git-fetch.ts`](https://github.com/getpaseo/paseo/blob/3e3a707f5a40c2e09536e0c167ea4417fca1c1d9/packages/server/src/server/workspace-git-fetch.ts).

## Terminals and remaining execution paths

Paseo accepts terminal commands/arguments and launches them through `node-pty`.
A profile could launch `docker exec -it --workdir /workspace CONTAINER /bin/bash`.
The terminal process receives `PASEO_WORKSPACE_ID`, usable by a trusted mapping
to the container. Interactive terminals need TTY handling; harness protocol
connections should not use a TTY. See [terminal implementation](https://github.com/getpaseo/paseo/blob/3e3a707f5a40c2e09536e0c167ea4417fca1c1d9/packages/server/src/terminal/terminal.ts)
and [profile schema](https://github.com/getpaseo/paseo/blob/3e3a707f5a40c2e09536e0c167ea4417fca1c1d9/packages/protocol/src/terminal-profile.ts).

A selectable profile does not enforce routing. Default terminals, explicit
command launches, scripts, host Git, MCP servers, and daemon-provided tools need
an execution-path audit. Test resize, Ctrl-C, exit, shell integration, and
container shutdown. Host file browsing must bound symlink resolution.

Setup/teardown execute as the host user. Worker-writable `paseo.json` automation
is unsafe against a hostile worker. The conversion marker is worker-controlled
too: its validation is a prototype guard, not a trusted lifecycle registry.
Production needs host-owned policy and identity mapping. Do not mount the Docker
socket, original Git metadata, or broad host credentials into workers. Network
namespaces also require explicit egress policy; they alone do not prohibit host
or sibling access. Containers share a kernel; microVM tradeoffs remain unevaluated.

## Evidence and next steps

The installed daemon and CLI reported Paseo 0.14.0, but its plugin runtime
rejected `server.addHook` as unavailable. The failed experimental registration
was removed. Worktree setup/teardown worked without a plugin, fork, restart,
or upgrade. The installed daemon copied a missing source `paseo.json` into new
worktrees even while uncommitted; recheck that behavior on upgrades.

Live tests used disposable background Tergeo workspaces:

- Setup produced an independent `.git` directory at the same workspace path.
- Checkout status recognized branch, base main, dirty state, and ownership.
- The checkout diff API returned the expected README edit. App UI interactions
  and file-browser symlink behavior were not tested.
- Reconciliation changed `mainRepoRoot` to the clone itself.
- Archive with restoration removed the directory and original Git registration.
- Disposable workspaces and source task branches were cleaned up.

Four automated disposable Git tests cover independent objects/refs/config,
file/Paseo-metadata preservation, repeated setup, dirty-checkout rejection,
project scoping, restoration, and removal. Run `mise run research:sandbox:test`.

Next: trusted lifecycle state; container/provider launcher; terminal and Git
routing; explicit fetch/merge-back; commit retention before archive; crash
recovery; network policy; and tests on the exact deployed Paseo build. This
prototype does not establish hostile-agent isolation.
