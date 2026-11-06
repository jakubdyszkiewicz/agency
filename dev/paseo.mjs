import { spawn, execFile } from "node:child_process";
import { promisify } from "node:util";
import { mkdir, writeFile, readFile, access, rm } from "node:fs/promises";

const run = promisify(execFile);
const home = process.env.PASEO_HOME;
if (!process.env.AWF_WORKSPACE?.startsWith("/")) throw new Error("AWF_WORKSPACE must be an absolute path");
const exists = path => access(path).then(() => true, () => false);
await mkdir(home, { recursive: true });
await mkdir("/state/awf", { recursive: true });
await mkdir(`${process.env.AWF_WORKSPACE}/.worktrees`, { recursive: true });
if (!await exists("/src/plugins/paseo-awf-board/node_modules/@getpaseo/plugin/package.json")) {
  console.log("Installing board dependencies...");
  await run("npm", ["ci", "--prefix", "/src/plugins/paseo-awf-board"], { timeout: 300000, maxBuffer: 8000000 });
}
const config = `${home}/config.json`;
if (!await exists(config)) {
  await writeFile(config, JSON.stringify({ version: 1, pluginsEnabled: true, worktrees: { root: `${process.env.AWF_WORKSPACE}/.worktrees` } }, null, 2));
}
const settings = `${home}/plugin-settings/awf-board`;
await mkdir(settings, { recursive: true });
const connection = `${settings}/connection.json`;
if (!await exists(connection)) await writeFile(connection, JSON.stringify({ version: 1, values: { serverUrl: process.env.AWF_SERVER, base: "main" } }));
else {
  const current = JSON.parse(await readFile(connection, "utf8"));
  if (current.values?.serverUrl === "http://127.0.0.1:8080") {
    current.values.serverUrl = process.env.AWF_SERVER;
    await writeFile(connection, JSON.stringify(current));
  }
}
// Agents run in this container, so publish its own CLI independently of AWF's state.
await run("/src/dev/build-awf.sh", [], { cwd: "/src", timeout: 300000, maxBuffer: 8000000 });
const marker = `${home}/.awf-dev-board-installed`;
await rm(marker, { force: true });
let child;
let stopping = false;
let ready = false;
for (const sig of ["SIGTERM", "SIGINT"]) process.on(sig, () => { stopping = true; child?.kill(sig); });
// A previous daemon can still be releasing its socket during container
// recreation. Retry a short-lived startup failure before reporting it.
for (let attempt = 1; attempt <= 5 && !ready; attempt++) {
  let exited = false;
  let exitCode;
  child = spawn("paseo", ["daemon", "run", "--home", home], { stdio: "inherit" });
  child.on("error", error => { console.error("Could not start Paseo:", error.message); exited = true; exitCode = 1; });
  child.on("exit", code => {
    exited = true;
    exitCode = code;
    if (ready || stopping) process.exit(stopping ? 0 : (code || 1));
  });
  const deadline = Date.now() + 120_000;
  while (Date.now() < deadline && !exited && !stopping) {
    try {
      const { stdout } = await run("paseo", ["--home", home, "status", "--json"], { timeout: 5000 });
      if (JSON.parse(stdout).connectedDaemon === "reachable" && !exited) { ready = true; break; }
    } catch { /* daemon is still starting */ }
    await new Promise(resolve => setTimeout(resolve, 500));
  }
  if (stopping) process.exit(0);
  if (!ready) {
    if (!exited) { child.kill("SIGTERM"); throw new Error("Paseo did not become ready within 120 seconds"); }
    if (attempt === 5) throw new Error(`Paseo exited during startup (code ${exitCode})`);
    console.error(`Paseo exited during startup; retrying (${attempt}/5)`);
    await new Promise(resolve => setTimeout(resolve, 2000));
  }
}
try {
  const { stdout } = await run("paseo", ["--home", home, "plugin", "ls", "--json"], { timeout: 15000 });
  const plugins = JSON.parse(stdout);
  if (!plugins.some(plugin => plugin.id === "awf-board")) {
    await run("paseo", ["--home", home, "plugin", "install", "/src/plugins/paseo-awf-board"], { timeout: 120000 });
  }
  const { stdout: updated } = await run("paseo", ["--home", home, "plugin", "ls", "--json"], { timeout: 15000 });
  if (!JSON.parse(updated).some(plugin => plugin.id === "awf-board" && plugin.status === "running")) throw new Error("AWF board plugin is not running");
  await writeFile(marker, "ready\n");
  console.log("AWF board plugin ready");
} catch (error) {
  console.error("Could not start the AWF board plugin:", error.stderr || error.message);
  child.kill("SIGTERM");
  process.exitCode = 1;
}
