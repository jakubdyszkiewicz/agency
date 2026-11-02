# Independent-checkout prototype scripts

Snapshot of the Tergeo experiment tested on 2026-11-02. See
[the research report](../../WORKER-SANDBOXING.md) for findings and limits.

| File | Purpose |
| --- | --- |
| `paseo.json` | Tested worktree setup/teardown commands |
| `setup.mjs` | Reads Paseo setup environment and invokes conversion |
| `swap.mjs` | Replaces linked metadata with independent clone metadata |
| `teardown.mjs` | Invokes restoration during archive |
| `restore.mjs` | Restores the registered `.git` pointer for deletion |
| `swap.test.mjs` | Four disposable Git integration tests |

These are tested machine-specific scripts, not a portable installer. The entry
points and configuration refer to `/root/dev/tergeo/scripts/paseo` and scope
conversion/restoration to `/root/dev/tergeo`. Adapt paths deliberately before
using elsewhere. Copying these examples does not enable hooks in AWF. `.mjs`
means JavaScript ES modules; Node runs these directly without dependencies.

From AWF's repository root, run `mise run research:sandbox:test`.

Setup preserves source files; teardown restores metadata so Paseo can delete
the directory. Archive deletes private commits unless already exported. Assume
one workspace per checkout. Keep teardown available for existing converted
workspaces when disabling future setup.
