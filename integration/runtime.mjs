import { spawn, execFile } from "node:child_process";
import { promisify } from "node:util";
import { mkdir, readFile, writeFile, rm, access, rename } from "node:fs/promises";

const execute = promisify(execFile);
const root = "/test", project = `${root}/project`, home = process.env.PASEO_HOME;
const children = [], readyFile = `${root}/ready.json`;
// Real providers the E2E suite enables; the integration suite uses only the mock.
const providers = (process.env.AGENCY_TEST_PROVIDERS ?? "").split(",").map(name => name.trim()).filter(Boolean);
let stopping = false;

async function exists(filename) {
  try { await access(filename); return true; } catch { return false; }
}

function start(command, args, env = process.env) {
  const child = spawn(command, args, { stdio: "inherit", env });
  children.push(child);
  child.on("error", error => { console.error(error); void stop(1); });
  child.on("exit", () => { if (!stopping) void stop(1); });
}

async function stop(code) {
  if (stopping) return;
  stopping = true;
  await rm(readyFile, { force: true });
  await execute("paseo", ["daemon", "stop", "--home", home, "--force"], { timeout: 5000 }).catch(() => {});
  for (const child of children) child.kill("SIGTERM");
  process.exit(code);
}

process.on("SIGTERM", () => void stop(0));
process.on("SIGINT", () => void stop(0));

async function poll(check) {
  const deadline = Date.now() + 90_000;
  let last;
  while (Date.now() < deadline && !stopping) {
    try { return await check(); } catch (error) { last = error; }
    await new Promise(resolve => setTimeout(resolve, 200));
  }
  throw last ?? new Error("Test runtime startup timed out");
}

async function paseo(...args) {
  const { stdout } = await execute("paseo", ["--home", home, ...args, "--json"], { timeout: 15_000, maxBuffer: 4_000_000 });
  const value = JSON.parse(stdout);
  if (value.error) throw new Error(JSON.stringify(value.error));
  return value;
}

try {
  await mkdir(home, { recursive: true });
  await mkdir(process.env.HOME, { recursive: true });
  await mkdir(project, { recursive: true });
  await rm(readyFile, { force: true });
  if (!await exists(`${home}/config.json`)) {
    await writeFile(`${home}/config.json`, JSON.stringify({
      version: 1, pluginsEnabled: true, worktrees: { root: `${root}/worktrees` },
      agents: { providers: Object.fromEntries(["claude", "codex", "copilot", "opencode", "pi", "omp", "antigravity", "muse"].map(name => [name, { enabled: providers.includes(name) }])) },
    }));
  }
  const settings = `${home}/plugin-settings/agency-ui`;
  await mkdir(settings, { recursive: true });
  if (!await exists(`${settings}/connection.json`)) {
    await writeFile(`${settings}/connection.json`, JSON.stringify({ version: 1, values: {
      serverUrl: process.env.AGENCY_SERVER, base: "main", token: process.env.AGENCY_TOKEN,
    } }));
  }
  const { AGENCY_TOKEN: _token, ...daemonEnv } = process.env;
  start("paseo", ["daemon", "run", "--home", home], daemonEnv);
  await poll(async () => {
    const response = await fetch(`${process.env.AGENCY_SERVER}/api/v1/board`, { signal: AbortSignal.timeout(2000), headers: { authorization: `Bearer ${process.env.AGENCY_TOKEN}` } });
    if (!response.ok) throw new Error(`Agency startup returned ${response.status}`);
  });
  const status = await poll(async () => {
    const result = await paseo("status");
    if (result.connectedDaemon !== "reachable") throw new Error("Paseo is not ready");
    return result;
  });
  if (status.relay.enabled || !status.providers.some(provider => provider.provider === "mock" && provider.available)) {
    throw new Error("Test runtime requires disabled relay and an available mock provider");
  }
  for (const name of providers) {
    if (!status.providers.some(provider => provider.provider === name && provider.available)) {
      throw new Error(`Test runtime requires an available ${name} provider: ${JSON.stringify(status.providers)}`);
    }
  }
  if (!await exists(`${project}/.git`)) {
    await execute("git", ["init", "-b", "main", project]);
    await writeFile(`${project}/README.md`, "Isolated Agency integration project\n");
    await execute("git", ["-C", project, "add", "."]);
    await execute("git", ["-C", project, "-c", "user.name=Agency Test", "-c", "user.email=test@example.invalid", "commit", "-m", "test fixture"]);
  }
  const projects = await paseo("project", "ls");
  const registered = projects.find(record => record.path === project) ?? await paseo("project", "create", project);
  const records = JSON.parse(await readFile(`${home}/projects/projects.json`, "utf8"));
  const projectKey = records.find(record => record.projectId === registered.projectId)?.projectKey;
  if (!projectKey) throw new Error("Test Paseo project key missing");
  if (process.env.AGENCY_TEST_UI === "1") await paseo("plugin", "install", "/opt/agency-ui");
  await writeFile(`${readyFile}.tmp`, JSON.stringify({ root, project, home, projectId: registered.projectId, projectKey, paseoVersion: status.daemonVersion }));
  await rename(`${readyFile}.tmp`, readyFile);
  console.log(`Agency/Paseo test runtime ready (${status.daemonVersion})`);
} catch (error) {
  console.error(error);
  await stop(1);
}
