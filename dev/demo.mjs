import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { access, mkdir, readFile, readdir, writeFile } from "node:fs/promises";
const run = promisify(execFile);
const project = `${process.env.AGENCY_WORKSPACE}/agency-demo`;
const home = process.env.PASEO_HOME;
const server = process.env.AGENCY_SERVER || "http://agency:8080";
if (!process.env.AGENCY_WORKSPACE?.startsWith("/")) throw new Error("AGENCY_WORKSPACE must be an absolute path");
const exists = path => access(path).then(() => true, () => false);
const paseo = async (...args) => JSON.parse((await run("paseo", ["--home", home, ...args, "--json"], { timeout: 30_000 })).stdout);
await mkdir(project, { recursive: true });
if (!await exists(`${project}/.git`)) {
  if ((await readdir(project)).length) throw new Error(`${project} exists and is not an empty Git repository; refusing to initialize it`);
  await run("git", ["init", "-b", "main", project]);
  await writeFile(`${project}/README.md`, "# Agency demo\n\nA disposable project for trying the Agency UI.\n");
  await run("git", ["-C", project, "add", "README.md"]);
  await run("git", ["-C", project, "-c", "user.name=Agency Demo", "-c", "user.email=agency-demo@localhost", "commit", "-m", "Initial demo project"]);
}
const projects = await paseo("project", "ls");
const registered = projects.find(record => record.path === project) ?? await paseo("project", "create", project);
const records = JSON.parse(await readFile(`${home}/projects/projects.json`, "utf8"));
const key = records.find(record => record.projectId === registered.projectId)?.projectKey;
if (!key) throw new Error("Paseo did not save the demo project key");
if (!process.env.AGENCY_TOKEN) throw new Error("AGENCY_TOKEN is required for demo setup");
const authorization = `Bearer ${process.env.AGENCY_TOKEN}`;
// The demo project has a project lead. It is configured but not started: start
// it with `mise run dev:run -- project lead start agency-demo` (it uses Codex).
const leadAgent = { name: "lead", provider: { kind: "codex", codex: {} }, prompt: "You are the lead of the Agency demo project. Groom features with the admin and turn them into small tickets." };
const lead = { agent: "lead" };
const apply = async config => {
  const response = await fetch(`${server}/api/v1/projects`, { method: "PUT", headers: { "content-type": "application/json", authorization }, body: JSON.stringify(config) });
  if (!response.ok) throw new Error(`Could not apply demo workflow (${response.status}): ${await response.text()}`);
};
const existing = await fetch(`${server}/api/v1/projects/agency-demo`, { headers: { authorization } });
if (existing.status === 404) {
  await apply({
    apiVersion: "agency/v1", kind: "Project", metadata: { project: "agency-demo" },
    spec: {
      repository: "github.com/example/agency-demo",
      agentRuntime: { type: "paseo", paseo: { projectKey: key } },
      agents: [{ name: "developer", provider: { kind: "codex", codex: {} }, prompt: "Follow the project instructions and describe the changes you make." }, leadAgent],
      lead,
      workflows: { feature: { stages: [
        { name: "design", agent: "developer", prompt: "Inspect the task and describe a concise plan." },
        { name: "implement", agent: "developer", prompt: "Implement the requested change and check your work." },
      ] } },
    },
  });
  console.log(`Demo project registered: ${project} (${key}) with a project lead; start it with: mise run dev:run -- project lead start agency-demo`);
} else if (!existing.ok) {
  throw new Error(`Could not check demo workflow (${existing.status}): ${await existing.text()}`);
} else {
  const saved = await existing.json();
  if (saved.spec?.agentRuntime?.paseo?.projectKey !== key) throw new Error(`The existing agency-demo workflow refers to another Paseo project. Use the original AGENCY_DEV_WORKSPACE or update the workflow deliberately; it was not overwritten.`);
  // Demo projects created before leads existed get one; nothing else changes.
  // A project whose agents already include "lead" was customized: leave it alone.
  if (!saved.spec.lead && !(saved.spec.agents ?? []).some(a => a.name === leadAgent.name)) {
    await apply({ ...saved, spec: { ...saved.spec, agents: [...(saved.spec.agents ?? []), leadAgent], lead } });
    console.log(`Demo project registered: ${project} (${key}). Added a project lead; start it with: mise run dev:run -- project lead start agency-demo`);
  } else {
    console.log(`Demo project registered: ${project} (${key}). Existing workflows were left unchanged.`);
  }
}
