// Seeds the development stack with sample projects, two workflows each, and
// tickets spread across their stages. Agents use Paseo's mock provider, so no
// real model is contacted. Existing seed projects are left unchanged.
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { access, mkdir, readFile, readdir, writeFile } from "node:fs/promises";
const run = promisify(execFile);
const home = process.env.PASEO_HOME;
const server = process.env.AWF_SERVER || "http://awf:8080";
if (!process.env.AWF_WORKSPACE?.startsWith("/")) throw new Error("AWF_WORKSPACE must be an absolute path");
if (!process.env.AWF_TOKEN) throw new Error("AWF_TOKEN is required for seeding");
const headers = { "content-type": "application/json", authorization: `Bearer ${process.env.AWF_TOKEN}` };
const exists = path => access(path).then(() => true, () => false);
const paseo = async (...args) => JSON.parse((await run("paseo", ["--home", home, ...args, "--json"], { timeout: 30_000 })).stdout);
async function api(method, path, body) {
  const response = await fetch(`${server}${path}`, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await response.text();
  return { status: response.status, ok: response.ok, body: text ? JSON.parse(text) : undefined, text };
}
const mock = { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } };
const agent = (name, prompt) => ({ name, provider: mock, prompt });
// checks maps a target stage to the command checks that guard entering it.
const chain = (stages, gated, checks) => stages.slice(0, -1).map((from, i) => ({
  from, to: stages[i + 1],
  ...(checks[stages[i + 1]] ? { execution: "worker-workspace", checks: checks[stages[i + 1]].map(([name, run]) => ({ name, kind: "command", command: { run, timeout: "60s" } })) } : {}),
  ...(gated === stages[i + 1] ? { gates: [{ name: "acceptance" }] } : {}),
}));
const workflow = (stages, gated, checks = {}) => ({
  initialStage: "backlog", startStage: stages[0][0],
  stages: stages.map(([name, agentName, prompt]) => agentName ? { name, agent: agentName, prompt } : { name, terminal: true }),
  transitions: chain(["backlog", ...stages.map(([name]) => name)], gated, checks),
});
// A stand-in test runner for sample checks. Create .demo-fail in a worktree to make it fail.
const checkScript = `#!/bin/sh
suite=\${1:-unit}
echo "Running \$suite checks"
echo
if [ -f .demo-fail ]; then
  echo "  ✓ cart › merges guest items on login"
  echo "  ✗ cart › applies a coupon once"
  echo "      expected 1 discount line, received 2"
  echo "      at test/cart.test.js:48:22"
  echo
  echo "1 failing, 41 passing (1.4s)"
  exit 1
fi
echo "  ✓ cart › merges guest items on login"
echo "  ✓ cart › applies a coupon once"
echo "  ✓ checkout › totals include tax"
echo
echo "42 passing (1.3s)"
`;
// Each ticket lists the stages it should pass through after dispatch. A gated
// stage prefixed with "?" is requested but left waiting for human acceptance. A stage
// prefixed with "!" is requested with a failing check, so the ticket stays put.
const projects = [
  {
    name: "storefront",
    agents: [agent("developer", "Build features for the storefront web app."), agent("reviewer", "Review storefront changes for correctness and UX.")],
    files: { "scripts/check.sh": checkScript },
    workflows: {
      feature: workflow([["design", "developer", "Plan the change."], ["implement", "developer", "Implement it."], ["review", "reviewer", "Review the change."], ["done"]], "done",
        { review: [["unit-tests", "sh scripts/check.sh unit"]], done: [["lint", "sh scripts/check.sh lint"]] }),
      bugfix: workflow([["triage", "developer", "Reproduce the bug."], ["fix", "developer", "Fix it with a regression test."], ["verify", "reviewer", "Verify the fix."], ["done"]], undefined,
        { verify: [["regression-test", "sh scripts/check.sh regression"]] }),
    },
    tickets: [
      ["feature", "Saved carts across devices", "Persist carts for signed-in users and merge on login.", ["design", "implement", "review", "?done"]],
      ["feature", "Product comparison table", "Compare up to four products side by side.", ["design", "implement", "!review"]],
      ["feature", "Gift card checkout", "Accept gift cards as a partial payment method.", ["design"]],
      ["feature", "Wishlist sharing", "Shareable public wishlist links.", ["design", "implement", "review", "done"]],
      ["feature", "Address autocomplete", "Use the places API on the shipping form.", ["design", "implement", "review", "done"]],
      ["feature", "Recently viewed carousel", "Show the last ten viewed products on the home page.", []],
      ["feature", "Dark mode", "Respect the system colour scheme.", []],
      ["bugfix", "Coupon applied twice on refresh", "Reloading the cart page applies the same coupon again.", ["triage", "fix"]],
      ["bugfix", "Broken image on Safari 17", "Hero banner shows a broken image icon.", ["triage"]],
      ["bugfix", "Search ignores diacritics", "'creme' does not match 'crème'.", ["triage", "fix", "verify", "done"]],
      ["bugfix", "Footer links 404 in German locale", "", []],
    ],
  },
  {
    name: "payments-api",
    agents: [agent("engineer", "Maintain the payments API."), agent("security", "Review changes for security and compliance.")],
    workflows: {
      feature: workflow([["spec", "engineer", "Write the API spec."], ["implement", "engineer", "Implement the endpoint."], ["security-review", "security", "Review for security issues."], ["done"]], "done"),
      incident: workflow([["investigate", "engineer", "Find the cause."], ["mitigate", "engineer", "Mitigate impact."], ["postmortem", "engineer", "Write the postmortem."], ["done"]]),
    },
    tickets: [
      ["feature", "Idempotency keys for refunds", "Reject duplicate refund requests with the same key.", ["spec", "implement", "security-review", "?done"]],
      ["feature", "Webhook signature v2", "HMAC-SHA256 signatures with timestamp tolerance.", ["spec", "implement"]],
      ["feature", "Partial captures", "Capture less than the authorized amount.", ["spec"]],
      ["feature", "Currency conversion quotes", "Lock FX quotes for 15 minutes.", ["spec", "implement", "security-review", "done"]],
      ["feature", "Payout batching", "Group payouts per merchant per day.", []],
      ["incident", "Elevated 502s from card processor", "Error rate rose to 4% at 09:12 UTC.", ["investigate", "mitigate"]],
      ["incident", "Delayed settlement reports", "Nightly report finished three hours late.", ["investigate", "mitigate", "postmortem"]],
      ["incident", "Duplicate webhook deliveries", "", ["investigate", "mitigate", "postmortem", "done"]],
    ],
  },
  {
    name: "docs-site",
    agents: [agent("writer", "Write clear developer documentation."), agent("editor", "Edit documentation for accuracy and tone.")],
    workflows: {
      content: workflow([["draft", "writer", "Draft the page."], ["edit", "editor", "Edit the draft."], ["published"]], "published"),
      maintenance: workflow([["fix", "writer", "Fix the docs issue."], ["check", "editor", "Check the fix."], ["done"]]),
    },
    tickets: [
      ["content", "Quickstart for webhooks", "End-to-end guide from signup to first webhook.", ["draft", "edit", "?published"]],
      ["content", "Migration guide v1 → v2", "", ["draft"]],
      ["content", "Glossary page", "", ["draft", "edit", "published"]],
      ["content", "SDK reference for Go", "Generate from doc comments.", []],
      ["maintenance", "Fix broken anchors in API reference", "", ["fix"]],
      ["maintenance", "Update screenshots for new dashboard", "", ["fix", "check", "done"]],
    ],
  },
];

async function registerProject(project) {
  const path = `${process.env.AWF_WORKSPACE}/${project.name}`;
  await mkdir(path, { recursive: true });
  if (!await exists(`${path}/.git`)) {
    if ((await readdir(path)).length) throw new Error(`${path} exists and is not an empty Git repository; refusing to initialize it`);
    await run("git", ["init", "-b", "main", path]);
    await writeFile(`${path}/README.md`, `# ${project.name}\n\nA disposable sample project for the AWF board.\n`);
    for (const [file, content] of Object.entries(project.files ?? {})) {
      await mkdir(`${path}/${file.split("/").slice(0, -1).join("/")}`, { recursive: true });
      await writeFile(`${path}/${file}`, content);
    }
    await run("git", ["-C", path, "add", "."]);
    await run("git", ["-C", path, "-c", "user.name=AWF Demo", "-c", "user.email=awf-demo@localhost", "commit", "-m", "Initial sample project"]);
  }
  const registered = (await paseo("project", "ls")).find(record => record.path === path) ?? await paseo("project", "create", path);
  const records = JSON.parse(await readFile(`${home}/projects/projects.json`, "utf8"));
  const key = records.find(record => record.projectId === registered.projectId)?.projectKey;
  if (!key) throw new Error(`Paseo did not save the project key for ${path}`);
  return key;
}

async function waitFor(ticketId, predicate, timeout = 60_000) {
  const until = Date.now() + timeout;
  for (;;) {
    const ticket = (await api("GET", `/api/v1/tickets/${ticketId}`)).body;
    if (predicate(ticket)) return ticket;
    if (Date.now() > until) throw new Error(`Timed out waiting for ticket ${ticketId}`);
    await new Promise(resolve => setTimeout(resolve, 1000));
  }
}

for (const project of projects) {
  if ((await api("GET", `/api/v1/projects/${project.name}`)).status !== 404) { console.log(`${project.name}: already exists, skipped`); continue; }
  const key = await registerProject(project);
  const applied = await api("PUT", "/api/v1/projects", {
    apiVersion: "awf/v1", kind: "Project", metadata: { project: project.name },
    spec: { agentRuntime: { type: "paseo", paseo: { projectKey: key } }, agents: project.agents, workflows: project.workflows },
  });
  if (!applied.ok) throw new Error(`Could not apply ${project.name} (${applied.status}): ${applied.text}`);
  for (const [workflowName, title, description, path] of project.tickets) {
    const created = await api("POST", "/api/v1/tickets", { project: project.name, workflow: workflowName, title, description });
    if (!created.ok) throw new Error(`Could not create "${title}": ${created.text}`);
    const id = created.body.id;
    if (path.length) {
      const dispatched = await api("POST", `/api/v1/tickets/${id}/dispatch`, { server_url: server, base: "main", provider: "mock", model: "e2e-fast-stream", mode: "load-test" });
      if (!dispatched.ok) throw new Error(`Could not dispatch "${title}": ${dispatched.text}`);
      for (const step of path) {
        const to = step.replace(/^[?!]/, "");
        if (step.startsWith("!")) {
          await writeFile(`${dispatched.body.workspace.directory}/.demo-fail`, "");
          const current = await waitFor(id, t => !!t.agent && (!t.handoff || t.handoff.status === "sent"));
          const attempt = await api("POST", `/api/v1/tickets/${id}/transitions`, { to, agent_id: current.agent.agent_id });
          if (attempt.ok) throw new Error(`Expected a failing check for "${title}"`);
          continue;
        }
        const current = await waitFor(id, t => !!t.agent && (!t.handoff || t.handoff.status === "sent"));
        const transition = () => api("POST", `/api/v1/tickets/${id}/transitions`, { to, agent_id: current.agent.agent_id });
        let moved = await transition();
        if (!moved.ok && moved.text.includes("waiting_for_human") && !step.startsWith("?")) {
          const gate = (await api("GET", `/api/v1/tickets/${id}`)).body.human_gates.find(g => g.status === "pending");
          const accepted = await api("POST", `/api/v1/tickets/${id}/accept`, { approval_id: gate.id });
          if (!accepted.ok) throw new Error(`Could not accept "${title}": ${accepted.text}`);
          moved = await transition();
        }
        if (!moved.ok && !(step.startsWith("?") && moved.text.includes("waiting_for_human"))) throw new Error(`Could not move "${title}" to ${to}: ${moved.text}`);
      }
    }
    console.log(`${project.name}/${workflowName} #${id} ${title}`);
  }
}
console.log("Sample projects ready.");
