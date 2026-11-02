import { restoreWorktreeGit } from "./restore.mjs";

const path = process.env.PASEO_WORKTREE_PATH;
if (!path) throw new Error("This hook must run through Paseo worktree teardown");
console.log(JSON.stringify(await restoreWorktreeGit(path, { projectRoot: "/root/dev/tergeo" })));
