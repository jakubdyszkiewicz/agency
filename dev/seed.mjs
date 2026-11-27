// Seeds the development stack with sample projects, two workflows each, and
// tickets spread across their stages. Agents use Paseo's mock provider, so no
// real model is contacted. Existing seed projects are left unchanged.
//
// The design-reviews project adds tickets whose stage is guarded by an agent
// review: one approved, one in progress and one escalated to an admin. The seed
// acts as the stage agent and the reviewer with the credentials Agency would give
// them, so it needs AGENCY_SIGNING_KEY (dev/seed.sh passes it in).
import { execFile } from "node:child_process";
import { createHmac, randomUUID } from "node:crypto";
import { promisify } from "node:util";
import { access, mkdir, readFile, readdir, writeFile } from "node:fs/promises";
const run = promisify(execFile);
const home = process.env.PASEO_HOME;
const server = process.env.AGENCY_SERVER || "http://agency:8080";
if (!process.env.AGENCY_WORKSPACE?.startsWith("/")) throw new Error("AGENCY_WORKSPACE must be an absolute path");
if (!process.env.AGENCY_TOKEN) throw new Error("AGENCY_TOKEN is required for seeding");
const headers = { "content-type": "application/json", authorization: `Bearer ${process.env.AGENCY_TOKEN}` };
const exists = path => access(path).then(() => true, () => false);
const paseo = async (...args) => JSON.parse((await run("paseo", ["--home", home, ...args, "--json"], { timeout: 30_000 })).stdout);
async function api(method, path, body, token) {
  const response = await fetch(`${server}${path}`, { method, headers: token ? { ...headers, authorization: `Bearer ${token}` } : headers, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await response.text();
  return { status: response.status, ok: response.ok, body: text ? JSON.parse(text) : undefined, text };
}
const mock = { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } };
const agent = (name, prompt) => ({ name, provider: mock, prompt });
// Checks and gates apply when leaving the preceding stage.
const workflow = (stages, gated, checks = {}) => ({
  stages: stages.filter(([name]) => name !== "done").map(([name, agentName, prompt], i) => {
    const next = stages[i + 1]?.[0];
    const verification = {
      ...(checks[next] ? { execution: "worker-workspace", checks: checks[next].map(([name, run]) => ({ name, kind: "command", command: { run, timeout: "60s" } })) } : {}),
      ...(gated === next && next ? { gates: [{ name: "acceptance" }] } : {}),
    };
    return { name, agent: agentName, prompt, ...(Object.keys(verification).length ? { verification } : {}) };
  }),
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
// A stage that opens a pull request and looks after it until a human merges it.
// Mock agents cannot open real PRs, so the seeded tickets stop before that stage.
// A real PR stage also needs AGENCY_SERVER_GITHUB_TOKEN on the Agency server.
const withPullRequest = (flow, stage, maxRounds) => ({ stages: flow.stages.map(s => s.name === stage ? { ...s, pullRequest: { maxRounds } } : s) });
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
    name: "shipping-api",
    agents: [agent("developer", "Build and ship the shipping API.")],
    workflows: {
      feature: withPullRequest(workflow([["implement", "developer", "Implement the change."], ["pull-request", "developer", "Open the PR with gh, then look after it until it is merged."], ["done"]]), "pull-request", 5),
    },
    tickets: [
      ["feature", "Carrier rate shopping", "Compare rates across carriers at checkout.", ["implement"]],
      ["feature", "Label printing", "Print shipping labels as PDF.", []],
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
  const path = `${process.env.AGENCY_WORKSPACE}/${project.name}`;
  await mkdir(path, { recursive: true });
  if (!await exists(`${path}/.git`)) {
    if ((await readdir(path)).length) throw new Error(`${path} exists and is not an empty Git repository; refusing to initialize it`);
    await run("git", ["init", "-b", "main", path]);
    await writeFile(`${path}/README.md`, `# ${project.name}\n\nA disposable sample project for the Agency UI.\n`);
    for (const [file, content] of Object.entries(project.files ?? {})) {
      await mkdir(`${path}/${file.split("/").slice(0, -1).join("/")}`, { recursive: true });
      await writeFile(`${path}/${file}`, content);
    }
    await run("git", ["-C", path, "add", "."]);
    await run("git", ["-C", path, "-c", "user.name=Agency Demo", "-c", "user.email=agency-demo@localhost", "commit", "-m", "Initial sample project"]);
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
    apiVersion: "agency/v1", kind: "Project", metadata: { project: project.name },
    spec: { repository: `github.com/example/${project.name}`, agentRuntime: { type: "paseo", paseo: { projectKey: key } }, agents: project.agents, workflows: project.workflows },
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
          const attempt = await api("POST", `/api/v1/tickets/${id}/transitions`, { agent_id: current.agent.agent_id });
          if (attempt.ok) throw new Error(`Expected a failing check for "${title}"`);
          continue;
        }
        const current = await waitFor(id, t => !!t.agent && (!t.handoff || t.handoff.status === "sent"));
        const transition = () => api("POST", `/api/v1/tickets/${id}/transitions`, { agent_id: current.agent.agent_id });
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

// ---- Reviewed stages ----

const reviewProject = {
  name: "design-reviews",
  agents: [
    agent("designer", "Write precise designs. Commit your work before requesting a transition."),
    agent("design-reviewer", "You review designs. Never modify files, commit, or transition the ticket."),
  ],
  workflows: {
    feature: { stages: [
      { name: "design", agent: "designer", prompt: "Write the design with acceptance criteria and commit it.",
        verification: { execution: "worker-workspace", review: { maxRounds: 3, reviewers: [{ name: "design-review", agent: "design-reviewer", prompt: "Check the design is complete, testable and consistent with the existing APIs." }] } } },
      { name: "implement", agent: "designer", prompt: "Implement the approved design." },
    ] },
  },
};

// Signs a credential like the one Agency issues; the session binds it to one agent session.
function sign(subject, role, scope, session) {
  if (!process.env.AGENCY_SIGNING_KEY) throw new Error("AGENCY_SIGNING_KEY is required to act as an agent; run mise run dev:seed");
  const encode = value => Buffer.from(JSON.stringify(value)).toString("base64url");
  const now = Math.floor(Date.now() / 1000);
  const raw = `${encode({ alg: "HS256", typ: "JWT" })}.${encode({
    iss: "agency", aud: "agency-api", sub: subject.map(encodeURIComponent).join("/"), role,
    scope, iat: now - 5, exp: now + 24 * 3600, jti: randomUUID(), session_id: session,
  })}`;
  return `${raw}.${createHmac("sha256", process.env.AGENCY_SIGNING_KEY).update(raw).digest("base64url")}`;
}

// The credential Agency gives a named ticket agent session.
const agentToken = (project, ticketId, name, session) =>
  sign(["project", project, "ticket", String(ticketId), "agent", name], "project_agent", "ticket:read ticket:transition ticket:review", session);

// The credential Agency gives a project lead session.
const leadToken = (project, name, session) =>
  sign(["project", project, "lead", name], "project_lead", "projects:read tickets:read tickets:manage workers:manage", session);

async function must(response, what) {
  if (!response.ok && response.status !== 422) throw new Error(`${what} failed (${response.status}): ${response.text}`);
  return response;
}

// Commits a revision of the design document in the ticket's worktree and returns its hash.
async function commitDocument(directory, file, content, message) {
  await mkdir(`${directory}/${file.split("/").slice(0, -1).join("/")}`, { recursive: true });
  await writeFile(`${directory}/${file}`, content);
  await run("git", ["-C", directory, "add", "-A"]);
  await run("git", ["-C", directory, "-c", "user.name=Designer Agent", "-c", "user.email=designer@localhost", "commit", "-m", message]);
  return (await run("git", ["-C", directory, "rev-parse", "HEAD"])).stdout.trim();
}

// One reviewed design ticket, driven as its two agents through the real API.
async function reviewedTicket(project, title, description, file, revisions) {
  const created = await api("POST", "/api/v1/tickets", { project, workflow: "feature", title, description });
  if (!created.ok) throw new Error(`Could not create "${title}": ${created.text}`);
  const id = created.body.id;
  const dispatched = await api("POST", `/api/v1/tickets/${id}/dispatch`, { server_url: server, base: "main", provider: "mock", model: "e2e-fast-stream", mode: "load-test" });
  if (!dispatched.ok) throw new Error(`Could not dispatch "${title}": ${dispatched.text}`);
  const directory = dispatched.body.workspace.directory;
  const designer = agentToken(project, id, "designer", dispatched.body.dispatch_id);
  const settled = () => waitFor(id, t => !!t.agent && (!t.handoff || t.handoff.status === "sent"));
  const adminTransition = async () => api("POST", `/api/v1/tickets/${id}/transitions`, { agent_id: (await settled()).agent.agent_id });
  await must(await adminTransition(), "start");
  let reviewer = "";
  const as = (token, method, path, body) => api(method, `/api/v1/tickets/${id}${path}`, body, token).then(r => must(r, `${method} ${path}`));
  const waitFor_ = (agentName, purpose) => waitFor(id, t => t.handoff?.purpose === purpose && t.handoff.status === "sent" && t.agent?.name === agentName);
  const review = async () => (await api("GET", `/api/v1/tickets/${id}`)).body.review;
  const finding = async (reviewId, f) => (await as(reviewer, "POST", `/reviews/${reviewId}/findings`, f)).body;
  const reply = (reviewId, number, token, action, message) => as(token, "POST", `/reviews/${reviewId}/findings/${number}/replies`, { action, ...(message ? { message } : {}) });
  const commit = (n, message) => commitDocument(directory, file, revisions[n], message);
  // The stage agent asks to leave the stage; Agency hands the committed work to the reviewer.
  const submitWork = async () => {
    const response = await adminTransition();
    if (response.status !== 422 || response.body.verification?.status !== "waiting_for_review") throw new Error(`Expected a review for "${title}": ${response.text}`);
    const turn = await waitFor_("design-reviewer", "review_request");
    reviewer ||= agentToken(project, id, "design-reviewer", turn.handoff.id);
    return (await review()).id;
  };
  const endRound = async (reviewId, summary) => {
    await as(reviewer, "POST", `/reviews/${reviewId}/submit`, { summary });
    await waitFor(id, t => ["sent", "canceled"].includes(t.handoff?.status) || t.review?.status === "escalated");
    return review();
  };
  return { id, directory, designer, get reviewer() { return reviewer; }, as, finding, reply, commit, submitWork, endRound, waitFor_, review, adminTransition };
}

async function seedReviews() {
  const project = reviewProject;
  if ((await api("GET", `/api/v1/projects/${project.name}`)).status !== 404) { console.log(`${project.name}: already exists, skipped`); return; }
  if (!process.env.AGENCY_SIGNING_KEY) { console.log(`${project.name}: skipped, AGENCY_SIGNING_KEY is not set (run mise run dev:seed)`); return; }
  const key = await registerProject(project);
  const applied = await api("PUT", "/api/v1/projects", {
    apiVersion: "agency/v1", kind: "Project", metadata: { project: project.name },
    spec: { repository: `github.com/example/${project.name}`, agentRuntime: { type: "paseo", paseo: { projectKey: key } }, agents: project.agents, workflows: project.workflows },
  });
  if (!applied.ok) throw new Error(`Could not apply ${project.name} (${applied.status}): ${applied.text}`);
  const P = project.name;

  // 1. Approved after two rounds: a fixed finding, a disputed one the reviewer accepted, and a suggestion.
  {
    const file = "docs/rate-limiting.md";
    const t = await reviewedTicket(P, "Approved: API rate limiting design", "Limit requests per API key and tell clients when they are throttled.", file, [
      "# Rate limiting\n\nEach API key may send 100 requests per minute. Requests above the limit are rejected.\n\n## Limits\n\nLimits apply per key.\n",
      "# Rate limiting\n\nEach API key may send 100 requests per minute. Requests above the limit are rejected\nwith `429 Too Many Requests` and a `Retry-After` header in seconds.\n\n## Limits\n\nLimits apply per key. Keys of the same organization do not share a budget, so one\norganization can multiply its quota by creating keys. Organizations are capped at\n1000 requests per minute across all keys.\n\n## Acceptance criteria\n\n- The 101st request in a minute returns 429 with `Retry-After`.\n- Headers `X-RateLimit-Remaining` and `X-RateLimit-Reset` are present on every response.\n",
    ]);
    await commitDocument(t.directory, file, "# Rate limiting\n\nEach API key may send 100 requests per minute. Requests above the limit are rejected.\n\n## Limits\n\nLimits apply per key.\n", "Draft rate limiting design");
    const reviewId = await t.submitWork();
    const f1 = await t.finding(reviewId, { severity: "blocking", file, line: 3, title: "Rejected requests have no defined response", body: "The design says requests are *rejected* but not how. Clients need a status code and a way to learn when to retry, otherwise they will hammer the API." });
    const f2 = await t.finding(reviewId, { severity: "blocking", file, line: 9, title: "Limits per key can be bypassed with many keys", body: "A customer can create ten keys and get ten times the quota. State whether limits also apply per organization." });
    const f3 = await t.finding(reviewId, { severity: "suggestion", file, line: 1, title: "Add a short rationale", body: "One paragraph on why 100 per minute would help reviewers judge the number." });
    await t.endRound(reviewId, "Two blocking gaps: the throttling response and quota bypass.");
    await t.waitFor_("designer", "review_response");
    await t.commit(1, "Define 429 response and organization cap");
    await t.reply(reviewId, f1.number, t.designer, "fixed", "Documented the 429 status, the Retry-After header and acceptance criteria.");
    await t.reply(reviewId, f2.number, t.designer, "disputed", "Organizations are already capped at 1000 requests per minute across all keys (see Limits), so many keys cannot multiply the quota.");
    await t.reply(reviewId, f3.number, t.designer, "declined", "The number comes from the product requirement; the rationale lives in the ticket.");
    await t.submitWork();
    await t.reply(reviewId, f1.number, t.reviewer, "resolved", "429 with Retry-After is exactly what clients need.");
    await t.reply(reviewId, f2.number, t.reviewer, "resolved", "Agreed, the organization cap closes the gap. The wording is clear now.");
    const done = await t.endRound(reviewId, "Both blockers are resolved. Approved.");
    if (done.status !== "approved") throw new Error(`Expected an approved review, got ${done.status}`);
    await t.waitFor_("designer", "review_result");
    console.log(`${P}/feature #${t.id} approved review`);
  }

  // 2. Approved in one round with only a suggestion, then moved on to implementation.
  {
    const file = "docs/audit-log.md";
    const t = await reviewedTicket(P, "Shipped: Audit log retention", "Keep audit events for 400 days and make them exportable.", file, [
      "# Audit log retention\n\nAudit events are kept for 400 days, then deleted by a nightly job.\n\n## Acceptance criteria\n\n- Events older than 400 days are deleted within 24 hours.\n- Admins can export events as CSV.\n",
    ]);
    await t.commit(0, "Design audit log retention");
    const reviewId = await t.submitWork();
    const f1 = await t.finding(reviewId, { severity: "suggestion", file, line: 3, title: "Mention the deletion job's failure alert", body: "Not required for approval, but an alert on a failed nightly run would be worth a sentence." });
    const done = await t.endRound(reviewId, "Clear and testable. Approved with one optional suggestion.");
    if (done.status !== "approved") throw new Error(`Expected an approved review, got ${done.status}`);
    await t.waitFor_("designer", "review_result");
    await t.reply(reviewId, f1.number, t.designer, "declined", "Alerting is covered by the operations runbook, not by this design.");
    await must(await t.adminTransition(), "advance");
    console.log(`${P}/feature #${t.id} approved review, advanced to implement`);
  }

  // 3. In progress: round 2 of 3, the designer has answered but not yet resubmitted.
  {
    const file = "docs/search-indexing.md";
    const t = await reviewedTicket(P, "In review: Search indexing pipeline", "Index product changes within a minute of an edit.", file, [
      "# Search indexing\n\nProduct edits publish an event. A worker consumes it and updates the search index.\n\n## Failure handling\n\nFailed updates are retried.\n",
      "# Search indexing\n\nProduct edits publish an event. A worker consumes it and updates the search index.\n\n## Failure handling\n\nFailed updates are retried up to 5 times with exponential backoff (1s, 2s, 4s, 8s, 16s)\nand then moved to a dead-letter queue that pages the on-call engineer.\n\n## Ordering\n\nEvents for one product are processed in order. Different products may be processed in\nparallel.\n\n## Capacity\n\nA full reindex runs at 500 products per second.\n",
      "# Search indexing\n\nProduct edits publish an event. A worker consumes it and updates the search index.\n\n## Failure handling\n\nFailed updates are retried up to 5 times with exponential backoff (1s, 2s, 4s, 8s, 16s)\nand then moved to a dead-letter queue that pages the on-call engineer.\n\n## Ordering\n\nEvents for one product are processed in order. Different products may be processed in\nparallel.\n\n## Capacity\n\nA full reindex runs at 500 products per second and is throttled to 50 per second while\nthe live index serves more than 200 queries per second.\n",
    ]);
    await commitDocument(t.directory, file, "# Search indexing\n\nProduct edits publish an event. A worker consumes it and updates the search index.\n\n## Failure handling\n\nFailed updates are retried.\n", "Draft search indexing design");
    const reviewId = await t.submitWork();
    const f1 = await t.finding(reviewId, { severity: "blocking", file, line: 6, title: "Retries have no bound", body: "*Retried* forever would block the queue. State the number of attempts, the backoff and what happens to events that keep failing." });
    const f2 = await t.finding(reviewId, { severity: "blocking", file, line: 1, title: "Edits may be applied out of order", body: "Two quick edits to one product could reach the index in the wrong order and leave stale data. Define the ordering guarantee." });
    const f3 = await t.finding(reviewId, { severity: "suggestion", file, line: 1, title: "Name the index technology", body: "Readers should not need to guess which search engine is meant." });
    await t.endRound(reviewId, "Failure handling and ordering need to be specified.");
    await t.waitFor_("designer", "review_response");
    await t.commit(1, "Specify retries, ordering and capacity");
    await t.reply(reviewId, f1.number, t.designer, "fixed", "Five attempts with exponential backoff, then a dead-letter queue that pages on-call.");
    await t.reply(reviewId, f2.number, t.designer, "disputed", "Ordering is guaranteed per product by the partitioning key, see the new Ordering section.");
    await t.reply(reviewId, f3.number, t.designer, "applied", "Named the search engine in the first paragraph.");
    await t.submitWork();
    await t.reply(reviewId, f1.number, t.reviewer, "resolved", "Bounded retries and the dead-letter queue are what I wanted.");
    await t.reply(reviewId, f2.number, t.reviewer, "reopened", "Per-product order is fine, but the reindex job writes concurrently with live updates. Which one wins?");
    const f4 = await t.finding(reviewId, { severity: "blocking", file, line: 15, title: "Reindex can overload the live index", body: "500 products per second during a reindex will compete with search traffic. Say how the reindex is throttled." });
    const round2 = await t.endRound(reviewId, "One finding reopened, one regression in the new Capacity section.");
    if (round2.status !== "changes_requested") throw new Error(`Expected changes requested, got ${round2.status}`);
    await t.waitFor_("designer", "review_response");
    await t.commit(2, "Throttle reindex while serving queries");
    await t.reply(reviewId, f2.number, t.designer, "disputed", "A reindex write carries the event version; the index keeps the highest version, so concurrent writes cannot regress a document.");
    await t.reply(reviewId, f4.number, t.designer, "fixed", "Throttled to 50 per second while the live index serves more than 200 queries per second.");
    console.log(`${P}/feature #${t.id} review in progress (round 2/3)`);
  }

  // 4. Escalated: three rounds without agreement on two findings. An admin has to decide.
  {
    const file = "docs/event-bus.md";
    const t = await reviewedTicket(P, "Escalated: Event bus delivery guarantees", "Define how services publish and consume domain events.", file, [
      "# Event bus\n\nServices publish domain events to the bus. Consumers subscribe by topic.\n\n## Delivery\n\nEvents are delivered at most once.\n\n## Retention\n\nEvents are kept while consumers read them.\n",
      "# Event bus\n\nServices publish domain events to the bus. Consumers subscribe by topic.\n\n## Delivery\n\nEvents are delivered at most once. A consumer that is down misses the events published\nwhile it was down; it must reconcile from the source service's API.\n\n## Retention\n\nEvents are kept for 24 hours and then discarded.\n\n## Schema\n\nPayloads are JSON with a `type` and a `version` field.\n",
      "# Event bus\n\nServices publish domain events to the bus. Consumers subscribe by topic.\n\n## Delivery\n\nEvents are delivered at most once. A consumer that is down misses the events published\nwhile it was down; it must reconcile from the source service's API. Reconciliation is\nrun by each consumer on start-up and every hour.\n\n## Retention\n\nEvents are kept for 24 hours and then discarded. Replay of older events is out of scope\nfor the first release.\n\n## Schema\n\nPayloads are JSON with a `type` and a `version` field. Consumers ignore unknown fields.\n",
    ]);
    await commitDocument(t.directory, file, "# Event bus\n\nServices publish domain events to the bus. Consumers subscribe by topic.\n\n## Delivery\n\nEvents are delivered at most once.\n\n## Retention\n\nEvents are kept while consumers read them.\n", "Draft event bus design");
    let reviewId = await t.submitWork();
    const f1 = await t.finding(reviewId, { severity: "blocking", file, line: 7, title: "At-most-once delivery loses billing events", body: "Billing and audit consumers cannot tolerate lost events. The design must offer at-least-once delivery with idempotent consumers." });
    const f2 = await t.finding(reviewId, { severity: "blocking", file, line: 11, title: "Retention is undefined", body: "*While consumers read them* is not a retention policy. Give a duration and say whether replay is supported." });
    await t.finding(reviewId, { severity: "blocking", file, line: 1, title: "No event schema or versioning", body: "Consumers need a documented payload shape and a rule for evolving it." });
    await t.endRound(reviewId, "Delivery guarantees, retention and schemas are missing.");
    await t.waitFor_("designer", "review_response");
    await t.commit(1, "Add retention and schema sections");
    await t.reply(reviewId, f1.number, t.designer, "disputed", "At-most-once keeps the bus simple and fast. Consumers that need every event reconcile from the source API, as documented in Delivery.");
    await t.reply(reviewId, f2.number, t.designer, "fixed", "Retention is 24 hours.");
    await t.reply(reviewId, 3, t.designer, "fixed", "Added a Schema section with a type and version field.");
    await t.submitWork();
    await t.reply(reviewId, f1.number, t.reviewer, "reopened", "Reconciliation by polling is not a delivery guarantee. Billing needs at-least-once or an explicit decision to accept loss.");
    await t.reply(reviewId, f2.number, t.reviewer, "reopened", "24 hours says nothing about replay. Can a new consumer read history, or not?");
    await t.reply(reviewId, 3, t.reviewer, "resolved", "Good enough for a first version.");
    await t.endRound(reviewId, "Two findings are still open.");
    await t.waitFor_("designer", "review_response");
    await t.commit(2, "Clarify reconciliation and replay");
    await t.reply(reviewId, f1.number, t.designer, "disputed", "We accept loss for the first release and reconcile hourly. At-least-once is planned for the second release.");
    await t.reply(reviewId, f2.number, t.designer, "fixed", "Stated that replay of older events is out of scope for the first release.");
    await t.submitWork();
    await t.reply(reviewId, f1.number, t.reviewer, "reopened", "Silently accepting loss of billing events is a business decision, not a design detail. I cannot approve without an owner's sign-off.");
    await t.reply(reviewId, f2.number, t.reviewer, "reopened", "Out of scope is fine, but then onboarding a consumer needs a documented bootstrap path.");
    const last = await t.endRound(reviewId, "Round limit reached with two findings the agents cannot settle.");
    if (last.status !== "escalated") throw new Error(`Expected an escalated review, got ${last.status}`);
    console.log(`${P}/feature #${t.id} review escalated, waiting for an admin`);
  }
}

await seedReviews();
console.log("Reviewed design tickets ready.");

// ---- Project lead ----
//
// mobile-app has a running project lead (a mock agent). The seed acts as the
// lead and its workers with the credentials Agency would give them: the lead
// creates and dispatches tickets, workers ask it questions, and the two
// exchange messages, all through Agency. internal-tools has no lead, so its
// worker's question goes straight to the admin.

const leadProject = {
  name: "mobile-app",
  agents: [
    agent("lead", "You are the lead of the mobile app. Groom features with the admin and turn them into small tickets."),
    agent("developer", "Build features for the iOS and Android apps."),
  ],
  lead: { agent: "lead", prompt: "Prefer finishing features over starting new ones." },
  workflows: {
    feature: workflow([["design", "developer", "Plan the change."], ["implement", "developer", "Implement it."], ["done"]]),
  },
};
const noLeadProject = {
  name: "internal-tools",
  agents: [agent("developer", "Maintain internal tools.")],
  workflows: {
    feature: workflow([["design", "developer", "Plan the change."], ["implement", "developer", "Implement it."], ["done"]]),
  },
};

async function applyProject(project) {
  const key = await registerProject(project);
  const applied = await api("PUT", "/api/v1/projects", {
    apiVersion: "agency/v1", kind: "Project", metadata: { project: project.name },
    spec: { repository: `github.com/example/${project.name}`, agentRuntime: { type: "paseo", paseo: { projectKey: key } }, agents: project.agents, ...(project.lead ? { lead: project.lead } : {}), workflows: project.workflows },
  });
  if (!applied.ok) throw new Error(`Could not apply ${project.name} (${applied.status}): ${applied.text}`);
}

async function ok(response, what) {
  if (!response.ok) throw new Error(`${what} failed (${response.status}): ${response.text}`);
  return response.body;
}

// A ticket dispatched by `token` (the lead, or the admin when omitted) and moved
// to its first stage. Returns the ticket ID and its worker's credential.
async function workingTicket(project, title, description, token) {
  const created = await ok(await api("POST", "/api/v1/tickets", { project, workflow: "feature", title, description }, token), `create "${title}"`);
  const options = token ? { server_url: server, base: "main" } : { server_url: server, base: "main", provider: "mock", model: "e2e-fast-stream", mode: "load-test" };
  const dispatched = await ok(await api("POST", `/api/v1/tickets/${created.id}/dispatch`, options, token), `dispatch "${title}"`);
  const current = await waitFor(created.id, t => !!t.agent && (!t.handoff || t.handoff.status === "sent"));
  await ok(await api("POST", `/api/v1/tickets/${created.id}/transitions`, { agent_id: current.agent.agent_id }), `start "${title}"`);
  return { id: created.id, worker: agentToken(project, created.id, "developer", dispatched.dispatch_id) };
}

async function seedLead() {
  if ((await api("GET", `/api/v1/projects/${leadProject.name}`)).status !== 404) { console.log(`${leadProject.name}: already exists, skipped`); return; }
  if (!process.env.AGENCY_SIGNING_KEY) { console.log(`${leadProject.name}: skipped, AGENCY_SIGNING_KEY is not set (run mise run dev:seed)`); return; }
  const P = leadProject.name;
  await applyProject(leadProject);
  // Leads never start on apply; the admin starts them.
  const started = await ok(await api("POST", `/api/v1/projects/${P}/lead`, { server_url: server }), "start the lead");
  const lead = leadToken(P, "lead", started.session_id);
  const ask = (t, body) => api("POST", `/api/v1/tickets/${t.id}/questions`, { body }, t.worker).then(r => ok(r, "ask"));
  // Answers and messages to a worker are on their way while the status says "Delivering …".
  const answered = id => waitFor(id, t => !(t.status_reason ?? "").startsWith("Delivering") && (!t.handoff || ["sent", "canceled"].includes(t.handoff.status)));

  // 1. Groomed by the lead and left in backlog.
  await ok(await api("POST", "/api/v1/tickets", { project: P, workflow: "feature", title: "Tablet layout", description: "Two-pane layout on screens wider than 900 dp: list on the left, details on the right.\n\nAcceptance criteria:\n- Rotating keeps the selected item.\n- Phones keep the single-pane layout." }, lead), "create backlog ticket");
  console.log(`${P}/feature Tablet layout (created by the lead, backlog)`);

  // 2. A question waiting for the lead.
  {
    const t = await workingTicket(P, "Offline mode for saved articles", "Saved articles open without a connection.", lead);
    await ask(t, "Should offline articles include images? That roughly triples storage per article.");
    console.log(`${P}/feature #${t.id} question waiting for the lead`);
  }

  // 3. Answered by the lead, then a message exchange while implementing.
  {
    const t = await workingTicket(P, "Push notification preferences", "Let users choose which notifications they receive.", lead);
    const q = await ask(t, "The design lists five categories, but the backend only knows three. Add the missing two to the backend, or merge them in the app?");
    await ok(await api("POST", `/api/v1/tickets/${t.id}/questions/${q.number}/answer`, { body: "Merge them in the app. Backend changes are out of scope; there is a separate ticket for that." }, lead), "answer");
    await answered(t.id);
    const current = await waitFor(t.id, tk => !!tk.agent);
    await ok(await api("POST", `/api/v1/tickets/${t.id}/transitions`, { agent_id: current.agent.agent_id }), "advance to implement");
    await ok(await api("POST", `/api/v1/tickets/${t.id}/messages`, { body: "Please keep the settings screen accessible: every toggle needs a label for screen readers." }, lead), "lead message");
    await answered(t.id);
    await ok(await api("POST", `/api/v1/tickets/${t.id}/messages`, { body: "Done for the toggles. The system permission prompt is outside the app and cannot be labelled." }, t.worker), "worker reply");
    console.log(`${P}/feature #${t.id} answered question and lead/worker messages`);
  }

  // 4. Escalated by the lead: waits for the admin.
  {
    const t = await workingTicket(P, "Biometric login", "Sign in with Face ID or fingerprint.", lead);
    const q = await ask(t, "Should biometric login also unlock payments, or only sign-in?");
    await ok(await api("POST", `/api/v1/tickets/${t.id}/questions/${q.number}/escalate`, { body: "Unlocking payments with biometrics is a security and compliance decision; needs your call." }, lead), "escalate");
    console.log(`${P}/feature #${t.id} question escalated to the admin`);
  }
}

async function seedNoLead() {
  if ((await api("GET", `/api/v1/projects/${noLeadProject.name}`)).status !== 404) { console.log(`${noLeadProject.name}: already exists, skipped`); return; }
  if (!process.env.AGENCY_SIGNING_KEY) { console.log(`${noLeadProject.name}: skipped, AGENCY_SIGNING_KEY is not set (run mise run dev:seed)`); return; }
  await applyProject(noLeadProject);
  const t = await workingTicket(noLeadProject.name, "Bulk user import", "Import users from a CSV file in the admin console.");
  await ok(await api("POST", `/api/v1/tickets/${t.id}/questions`, { body: "Should duplicates by email update the existing user or be skipped?" }, t.worker), "ask");
  await ok(await api("POST", `/api/v1/tickets/${t.id}/messages`, { body: "FYI: the CSV parser in the repository does not handle quoted newlines; I am replacing it." }, t.worker), "worker message");
  console.log(`${noLeadProject.name}/feature #${t.id} question waiting for the admin (no lead)`);
}

await seedLead();
await seedNoLead();
console.log("Project lead samples ready.");
