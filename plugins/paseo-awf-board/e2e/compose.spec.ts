import { test, expect } from "@playwright/test";
import { execFileSync } from "node:child_process";
import path from "node:path";

test("the opt-in Compose environment serves the AWF board", async ({ page }) => {
  test.skip(process.env.AWF_DEV_E2E !== "1", "Requires the explicitly started AWF development environment");
  const port = Number(process.env.AWF_DEV_PASEO_PORT || "16767");
  await page.goto(`http://127.0.0.1:${port}`);
  await page.getByText("AWF Board", { exact: true }).first().click();
  await expect(page.getByLabel("AWF server URL")).toHaveValue("http://127.0.0.1:8080");
  await expect(page.getByRole("button", { name: "New ticket", exact: true })).toBeVisible();
  await expect(page.getByText("awf-demo", { exact: false }).first()).toBeVisible();
});

test("the opt-in Compose environment dispatches a mock agent from the host URL", async ({ request }) => {
  test.skip(process.env.AWF_DEV_E2E !== "1", "Requires the explicitly started AWF development environment");
  const base = `http://127.0.0.1:${Number(process.env.AWF_DEV_SERVER_PORT || "18080")}`;
  const create = await request.post(`${base}/api/v1/tickets`, { data: { title: "Compose smoke test", project: "awf-demo", workflow: "feature" } });
  expect(create.ok()).toBeTruthy();
  const ticket = await create.json();
  const dispatch = await request.post(`${base}/api/v1/tickets/${ticket.id}/dispatch`, {
    timeout: 120_000,
    data: { server_url: base, base: "main", provider: "mock", model: "e2e-fast-stream", mode: "load-test" },
  });
  expect(dispatch.ok(), await dispatch.text()).toBeTruthy();
  const receipt = await dispatch.json();
  expect(receipt.agent_id).toBeTruthy();
  expect(receipt.workspace.directory).toContain(".worktrees");
  const loaded = await request.get(`${base}/api/v1/tickets/${ticket.id}`);
  expect((await loaded.json()).agent.agent_id).toBe(receipt.agent_id);
  // Codex launches login shells, which can reset PATH. Check the agent-facing
  // executable in that shell with the same caller identity used for transitions.
  const root = path.resolve(process.cwd(), "../..");
  const agentOutput = execFileSync(path.join(root, "dev/compose.sh"), ["exec", "-T", "-e", `PASEO_AGENT_ID=${receipt.agent_id}`, "paseo", "bash", "-lc", `awf ticket show ${ticket.id} -o json`], { cwd: root, encoding: "utf8", timeout: 30_000 });
  expect(JSON.parse(agentOutput).id).toBe(ticket.id);
  for (const to of ["design", "done"]) {
    const transition = await request.post(`${base}/api/v1/tickets/${ticket.id}/transitions`, { data: { to, agent_id: receipt.agent_id } });
    expect(transition.ok(), await transition.text()).toBeTruthy();
  }
  const archive = await request.post(`${base}/api/v1/tickets/${ticket.id}/archive`);
  expect(archive.ok(), await archive.text()).toBeTruthy();
  expect((await archive.json()).workspace_archive.status).toBe("archived");
  const remove = await request.delete(`${base}/api/v1/tickets/${ticket.id}`);
  expect(remove.status()).toBe(204);
});
