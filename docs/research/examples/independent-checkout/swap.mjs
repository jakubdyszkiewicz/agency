import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { cp, lstat, mkdtemp, readFile, realpath, rename, rm, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";

const exec = promisify(execFile);

async function git(cwd, ...args) {
  const { stdout } = await exec("git", ["-C", cwd, ...args], {
    timeout: 20_000,
    maxBuffer: 1024 * 1024,
    env: { ...process.env, GIT_TERMINAL_PROMPT: "0" },
  });
  return stdout.trim();
}

// Preserve the working directory and Paseo's registration; replace only .git.
// The original repository's registration intentionally remains stale until archive.
export async function swapWorktreeGit(worktree, { projectRoot }) {
  const sourceCommon = await realpath(await git(worktree.sourceCheckout, "rev-parse", "--path-format=absolute", "--git-common-dir"));
  const expectedCommon = await realpath(await git(projectRoot, "rev-parse", "--path-format=absolute", "--git-common-dir"));
  if (sourceCommon !== expectedCommon) return { swapped: false };

  const cwd = await realpath(worktree.path);
  if (cwd === await realpath(projectRoot)) throw new Error("Refusing to swap the source checkout");
  const dotGit = join(cwd, ".git");
  if ((await lstat(dotGit)).isDirectory()) {
    const marker = JSON.parse(await readFile(join(dotGit, "tergeo-independent-checkout.json"), "utf8"));
    if (marker.version !== 1 || await realpath(marker.originalGitdir + "/../..") !== expectedCommon) {
      throw new Error("Existing checkout was not converted from this project");
    }
    return { swapped: false, alreadyIndependent: true, path: cwd };
  }
  if (!(await lstat(dotGit)).isFile()) throw new Error("Expected a linked worktree .git pointer file");
  const previousGitdir = await realpath(await git(cwd, "rev-parse", "--absolute-git-dir"));
  const common = await realpath(await git(cwd, "rev-parse", "--path-format=absolute", "--git-common-dir"));
  if (common !== expectedCommon || previousGitdir === common) throw new Error("Unexpected worktree repository");
  const head = await git(cwd, "rev-parse", "HEAD");
  const branch = await git(cwd, "symbolic-ref", "--short", "HEAD");
  if (branch !== worktree.branch) throw new Error("Worktree branch changed before conversion");
  await git(cwd, "diff", "--quiet");
  await git(cwd, "diff", "--cached", "--quiet");

  // No local clone optimization: objects must not be alternates or hardlinks.
  // Clone metadata only, so ignored/untracked files from earlier hooks survive.
  const staging = await mkdtemp(join(dirname(cwd), ".tergeo-git-swap-"));
  const clone = join(staging, "clone");
  const savedPointer = join(staging, "original.git");
  let pointerMoved = false;
  let installed = false;
  try {
    await exec("git", ["clone", "--no-local", "--no-checkout", "--", worktree.sourceCheckout, clone], {
      timeout: 20_000,
      maxBuffer: 1024 * 1024,
      env: { ...process.env, GIT_TERMINAL_PROMPT: "0" },
    });
    await git(clone, "update-ref", `refs/heads/${branch}`, head);
    await git(clone, "symbolic-ref", "HEAD", `refs/heads/${branch}`);
    await git(clone, "read-tree", head);

    // Do not leave the original host checkout as the clone's origin.
    const remotes = (await git(worktree.sourceCheckout, "remote")).split("\n");
    if (remotes.includes("origin")) {
      const url = await git(worktree.sourceCheckout, "remote", "get-url", "origin");
      await git(clone, "remote", "set-url", "origin", url);
    } else {
      await git(clone, "remote", "remove", "origin");
    }
    // Paseo reads its base/ownership metadata relative to the active Git dir.
    try {
      await cp(join(previousGitdir, "paseo"), join(clone, ".git", "paseo"), { recursive: true, errorOnExist: true });
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    await writeFile(join(clone, ".git", "tergeo-independent-checkout.json"), JSON.stringify({
      version: 1, sourceCheckout: await realpath(worktree.sourceCheckout),
      originalGitdir: previousGitdir, originalGitPointer: await readFile(dotGit, "utf8"),
      initialCommit: head, branch,
    }, null, 2) + "\n");
    await rename(dotGit, savedPointer);
    pointerMoved = true;
    await rename(join(clone, ".git"), dotGit);
    installed = true;
    return { swapped: true, path: cwd, branch, head };
  } catch (error) {
    if (pointerMoved && !installed) await rename(savedPointer, dotGit);
    throw error;
  } finally {
    await rm(staging, { recursive: true, force: true });
  }
}
