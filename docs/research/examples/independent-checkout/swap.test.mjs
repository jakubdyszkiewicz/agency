import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtemp, mkdir, readFile, writeFile, stat, rm, readdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { swapWorktreeGit } from "./swap.mjs";
import { restoreWorktreeGit } from "./restore.mjs";

const git = (cwd, ...args) => execFileSync("git", ["-C", cwd, ...args], { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();
const commit = (cwd, message) => git(cwd, "-c", "user.name=Prototype Test", "-c", "user.email=test@example.com", "commit", "-am", message);

test("swap preserves files and Paseo metadata while isolating commits, refs, and objects", async () => {
  const root = await mkdtemp(join(tmpdir(), "tergeo-swap-test-"));
  try {
    const source = join(root, "source");
    const worker = join(root, "worker");
    await mkdir(source);
    git(source, "init", "-b", "main");
    await writeFile(join(source, "file.txt"), "original\n");
    git(source, "add", "file.txt");
    commit(source, "initial");
    git(source, "remote", "add", "origin", "https://example.com/tergeo.git");
    git(source, "worktree", "add", "-b", "worker", worker);
    const oldGitdir = git(worker, "rev-parse", "--absolute-git-dir");
    await mkdir(join(oldGitdir, "paseo"));
    const metadata = '{"baseRefName":"main","version":1}\n';
    await writeFile(join(oldGitdir, "paseo", "worktree.json"), metadata);
    await writeFile(join(worker, "local.env"), "keep me\n");
    const initialHead = git(worker, "rev-parse", "HEAD");
    assert.equal((await swapWorktreeGit({ path: worker, branch: "worker", sourceCheckout: source }, { projectRoot: source })).swapped, true);
    assert.equal((await stat(join(worker, ".git"))).isDirectory(), true);
    assert.equal(git(worker, "rev-parse", "--path-format=absolute", "--git-common-dir"), join(worker, ".git"));
    assert.equal(git(worker, "status", "--porcelain"), "?? local.env");
    assert.equal(await readFile(join(worker, "local.env"), "utf8"), "keep me\n");
    assert.equal(await readFile(join(worker, ".git", "paseo", "worktree.json"), "utf8"), metadata);
    assert.equal(git(worker, "remote", "get-url", "origin"), "https://example.com/tergeo.git");
    assert.equal((await swapWorktreeGit({ path: worker, branch: "worker", sourceCheckout: source }, { projectRoot: source })).alreadyIndependent, true);
    await assert.rejects(stat(join(worker, ".git", "objects", "info", "alternates")), { code: "ENOENT" });
    const objectInodes = async (repo) => {
      const objects = join(repo, ".git", "objects");
      const entries = await readdir(objects, { recursive: true });
      const stats = await Promise.all(entries.map((entry) => stat(join(objects, entry))));
      return new Set(stats.filter((entry) => entry.isFile()).map((entry) => `${entry.dev}:${entry.ino}`));
    };
    const sourceInodes = await objectInodes(source);
    assert.equal([...(await objectInodes(worker))].some((inode) => sourceInodes.has(inode)), false);
    await writeFile(join(worker, "file.txt"), "worker change\n");
    assert.match(git(worker, "diff"), /worker change/);
    commit(worker, "worker commit");
    assert.equal(git(source, "rev-parse", "worker"), initialHead);
    assert.notEqual(git(worker, "rev-parse", "HEAD"), initialHead);
    await writeFile(join(worker, ".git", "config"), await readFile(join(worker, ".git", "config"), "utf8") + "\n[prototype]\n\tprivate = true\n");
    assert.throws(() => git(source, "config", "--local", "--get", "prototype.private"));
    // Registration is intentionally retained for the managed-workspace experiment.
    assert.match(git(source, "worktree", "list", "--porcelain"), /worker/);
    assert.throws(() => git(source, "worktree", "remove", "--force", worker), /not a .git file/);
    await rm(source, { recursive: true });
    assert.match(git(worker, "show", "HEAD:file.txt"), /worker change/);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("dirty tracked files abort conversion without changing the .git pointer", async () => {
  const root = await mkdtemp(join(tmpdir(), "tergeo-swap-dirty-"));
  try {
    const source = join(root, "source"), worker = join(root, "worker");
    await mkdir(source); git(source, "init", "-b", "main");
    await writeFile(join(source, "file.txt"), "original\n");
    git(source, "add", "file.txt"); commit(source, "initial");
    git(source, "worktree", "add", "-b", "worker", worker);
    const pointer = await readFile(join(worker, ".git"), "utf8");
    await writeFile(join(worker, "file.txt"), "uncommitted\n");
    await assert.rejects(swapWorktreeGit({ path: worker, branch: "worker", sourceCheckout: source }, { projectRoot: source }));
    assert.equal(await readFile(join(worker, ".git"), "utf8"), pointer);
    assert.equal(await readFile(join(worker, "file.txt"), "utf8"), "uncommitted\n");
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("unrelated projects are left unchanged", async () => {
  const root = await mkdtemp(join(tmpdir(), "tergeo-swap-scope-"));
  try {
    const source = join(root, "source"), other = join(root, "other");
    await mkdir(source); await mkdir(other);
    git(source, "init"); git(other, "init");
    assert.deepEqual(await swapWorktreeGit({ sourceCheckout: other, path: "must-not-be-read", branch: "unused" }, { projectRoot: source }), { swapped: false });
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("restore enables Git removal and preserves private metadata until directory deletion", async () => {
  const root = await mkdtemp(join(tmpdir(), "tergeo-restore-test-"));
  try {
    const source = join(root, "source"), worker = join(root, "worker");
    await mkdir(source); git(source, "init", "-b", "main");
    await writeFile(join(source, "file.txt"), "original\n");
    git(source, "add", "file.txt"); commit(source, "initial");
    git(source, "worktree", "add", "-b", "worker", worker);
    await swapWorktreeGit({ path: worker, branch: "worker", sourceCheckout: source }, { projectRoot: source });
    await writeFile(join(worker, "file.txt"), "worker commit\n"); commit(worker, "worker change");
    const workerHead = git(worker, "rev-parse", "HEAD");
    const restored = await restoreWorktreeGit(worker, { projectRoot: source });
    assert.equal(restored.restored, true);
    assert.equal((await stat(join(worker, ".git"))).isFile(), true);
    assert.equal(git(worker, "rev-parse", "--path-format=absolute", "--git-common-dir"), join(source, ".git"));
    assert.equal(git(worker, `--git-dir=${restored.savedGit}`, "rev-parse", "HEAD"), workerHead);
    assert.equal((await restoreWorktreeGit(worker, { projectRoot: source })).alreadyLinked, true);
    git(source, "worktree", "remove", "--force", worker);
    await assert.rejects(stat(worker), { code: "ENOENT" });
    assert.equal(git(source, "worktree", "list", "--porcelain").includes(worker), false);
  } finally { await rm(root, { recursive: true, force: true }); }
});
