import { lstat, mkdtemp, readFile, realpath, rename, rmdir, writeFile } from "node:fs/promises";
import { join, relative, resolve, isAbsolute } from "node:path";

// Restore the real registration before Paseo validates ownership for deletion.
// Keep the independent metadata inside the workspace until Paseo deletes it.
export async function restoreWorktreeGit(path, { projectRoot }) {
  const cwd = await realpath(path);
  const dotGit = join(cwd, ".git");
  if ((await lstat(dotGit)).isFile()) return { restored: false, alreadyLinked: true };
  const marker = JSON.parse(await readFile(join(dotGit, "tergeo-independent-checkout.json"), "utf8"));
  const registrations = await realpath(join(projectRoot, ".git", "worktrees"));
  const originalGitdir = await realpath(marker.originalGitdir);
  const registrationName = relative(registrations, originalGitdir);
  if (marker.version !== 1 || !registrationName || registrationName.includes("/") || registrationName === ".." || isAbsolute(registrationName)) {
    throw new Error("Original registration is outside this project's worktrees directory");
  }
  const registeredPath = (await readFile(join(originalGitdir, "gitdir"), "utf8")).trim();
  if (resolve(registeredPath) !== dotGit) throw new Error("Original registration points to another workspace");
  const originalPointer = `gitdir: ${originalGitdir}\n`;
  const saved = await mkdtemp(join(cwd, ".paseo-archive-git-"));
  await rename(dotGit, join(saved, "git"));
  try {
    await writeFile(dotGit, originalPointer, { flag: "wx" });
  } catch (error) {
    await rename(join(saved, "git"), dotGit);
    await rmdir(saved);
    throw error;
  }
  return { restored: true, path: cwd, savedGit: join(saved, "git") };
}
