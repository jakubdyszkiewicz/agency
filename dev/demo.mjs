import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { access, mkdir, readFile, readdir, writeFile } from "node:fs/promises";
const run = promisify(execFile);
const project = `${process.env.AWF_WORKSPACE}/awf-demo`;
const home = process.env.PASEO_HOME;
const server = process.env.AWF_SERVER || "http://awf:8080";
if (!process.env.AWF_WORKSPACE?.startsWith("/")) throw new Error("AWF_WORKSPACE must be an absolute path");
const exists = path => access(path).then(() => true, () => false);
const paseo = async (...args) => JSON.parse((await run("paseo", ["--home", home, ...args, "--json"], { timeout: 30_000 })).stdout);
await mkdir(project, { recursive: true });
if (!await exists(`${project}/.git`)) {
  if ((await readdir(project)).length) throw new Error(`${project} exists and is not an empty Git repository; refusing to initialize it`);
  await run("git", ["init", "-b", "main", project]);
  await writeFile(`${project}/README.md`, "# AWF demo\n\nA disposable project for trying the AWF board.\n");
  await run("git", ["-C", project, "add", "README.md"]);
  await run("git", ["-C", project, "-c", "user.name=AWF Demo", "-c", "user.email=awf-demo@localhost", "commit", "-m", "Initial demo project"]);
}
const projects = await paseo("project", "ls");
const registered = projects.find(record => record.path === project) ?? await paseo("project", "create", project);
const records = JSON.parse(await readFile(`${home}/projects/projects.json`, "utf8"));
const key = records.find(record => record.projectId === registered.projectId)?.projectKey;
if (!key) throw new Error("Paseo did not save the demo project key");
if (!process.env.AWF_TOKEN) throw new Error("AWF_TOKEN is required for demo setup");
const authorization = `Bearer ${process.env.AWF_TOKEN}`;
const existing = await fetch(`${server}/api/v1/projects/awf-demo`, { headers: { authorization } });
if (existing.status === 404) {
  const config = {
    apiVersion: "awf/v1", kind: "Project", metadata: { project: "awf-demo" },
    spec: {
      agentRuntime: { type: "paseo", paseo: { projectKey: key } },
      agents: [{ name: "developer", provider: { kind: "codex", codex: {} }, prompt: "Follow the project instructions and describe the changes you make." }],
      workflows: { feature: { initialStage: "backlog", startStage: "design", stages: [
        { name: "design", agent: "developer", prompt: "Inspect the task and describe a concise plan." },
        { name: "implement", agent: "developer", prompt: "Implement the requested change and check your work." },
        { name: "done", terminal: true },
      ] } },
    },
  };
  const response = await fetch(`${server}/api/v1/projects`, { method: "PUT", headers: { "content-type": "application/json", authorization }, body: JSON.stringify(config) });
  if (!response.ok) throw new Error(`Could not apply demo workflow (${response.status}): ${await response.text()}`);
} else if (!existing.ok) {
  throw new Error(`Could not check demo workflow (${existing.status}): ${await existing.text()}`);
} else {
  const saved = await existing.json();
  if (saved.spec?.agentRuntime?.paseo?.projectKey !== key) throw new Error(`The existing awf-demo workflow refers to another Paseo project. Use the original AWF_DEV_WORKSPACE or update the workflow deliberately; it was not overwritten.`);
}
console.log(`Demo project registered: ${project} (${key}). Existing workflows were left unchanged.`);
