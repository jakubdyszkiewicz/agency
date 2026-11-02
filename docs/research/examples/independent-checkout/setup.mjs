import { swapWorktreeGit } from "./swap.mjs";

const path = process.env.PASEO_WORKTREE_PATH;
const sourceCheckout = process.env.PASEO_SOURCE_CHECKOUT_PATH ?? process.env.PASEO_ROOT_PATH;
const branch = process.env.PASEO_BRANCH_NAME;
if (!path || !sourceCheckout || !branch) {
  throw new Error("This hook must run through Paseo worktree setup (missing worktree environment)");
}
const result = await swapWorktreeGit({ path, sourceCheckout, branch }, { projectRoot: "/root/dev/tergeo" });
console.log(JSON.stringify(result));
