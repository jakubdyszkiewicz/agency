import { test, expect, poll, connectionField } from "./fixture";

test("a ticket's workspace row shows its stage and state, and updates as the ticket moves", async ({ page, harness }, testInfo) => {
  const ticket = JSON.parse((await harness.command("ticket", "create", "--project", "board-e2e", "--workflow", "feature", "--title", "Badge ticket", "-o", "json")).stdout);
  await harness.command("ticket", "dispatch", String(ticket.id), "-o", "json");
  const workspaceId = (await harness.api(`/api/v1/tickets/${ticket.id}`)).body.agent.workspace_id;
  expect(workspaceId).toBeTruthy();

  // Connect the plugin to this stack's Agency server; settings are stored on the daemon.
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  const connect = async (url: string) => {
    await (await connectionField(page)).fill(url);
    await page.getByLabel("Agency admin token").fill(harness.token);
    await page.getByRole("button", { name: "Connect", exact: true }).click();
  };
  await connect(harness.agencyUrl);
  await expect(page.getByRole("button", { name: "New ticket", exact: true })).toBeEnabled();

  // Leave the board; the sidebar badges do not need it open.
  await page.goto(harness.url);
  // Earlier specs left tickets and workspaces behind, so look only inside this ticket's row.
  const row = page.getByRole("button", { name: new RegExp(`^Agency #${ticket.id}: Badge ticket`) });
  const ticketBadge = (stage: string) => row.getByLabel(`Agency ticket ${ticket.id}, stage ${stage}`);
  const state = (label: string) => row.getByLabel(label, { exact: true });
  await expect(page.getByText(`Agency #${ticket.id}: Badge ticket`, { exact: true })).toBeVisible();
  await expect(ticketBadge("design")).toBeVisible();
  await expect(row.getByText(`#${ticket.id} design`, { exact: true })).toBeVisible();
  // The mock agent finishes its turn quickly, so the ticket is working or waiting for the agent's input.
  await expect(row.getByText(/^(working|needs you)$/)).toHaveCount(1);
  // A workspace that is not a ticket's, here the project's own, gets no Agency badge.
  const plain = page.getByRole("button", { name: /^Agency: host:/ });
  await expect(plain).toBeVisible();
  await expect(plain.getByLabel(/^Agency ticket/)).toHaveCount(0);

  await harness.command("ticket", "transition", String(ticket.id), "-o", "json");
  await expect(ticketBadge("implement")).toBeVisible({ timeout: 15_000 });

  const waiting = await harness.command("ticket", "transition", String(ticket.id), "-o", "json").then(() => "", e => String(e.stdout) + String(e.stderr));
  expect(waiting).toContain("waiting_for_human");
  await expect(state("Waiting for your acceptance")).toBeVisible({ timeout: 15_000 });
  await expect(row.getByText("needs you", { exact: true })).toBeVisible();
  await testInfo.attach("sidebar-needs-you", { body: await page.screenshot(), contentType: "image/png" });
  // AGENCY_DOCS_SCREENSHOT=path regenerates the documentation image (docs/static/images/ui-workspace-badges.png).
  if (process.env.AGENCY_DOCS_SCREENSHOT) await page.screenshot({ path: process.env.AGENCY_DOCS_SCREENSHOT, clip: { x: 0, y: 160, width: 320, height: 180 } });

  const gate = (await harness.api(`/api/v1/tickets/${ticket.id}`)).body.human_gates[0];
  const accepted = await harness.api(`/api/v1/tickets/${ticket.id}/accept`, { approval_id: gate.id });
  expect(accepted.status).toBeLessThan(300);
  await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.human_gates?.[0]?.wakeup?.status === "sent", 45_000);
  await harness.command("ticket", "transition", String(ticket.id), "-o", "json");
  await expect(row.getByLabel(`Agency ticket ${ticket.id}`, { exact: true })).toBeVisible({ timeout: 15_000 });
  await expect(state("Done")).toBeVisible();

  // A server that cannot serve the board removes the badges without an error in the sidebar.
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await connect(harness.agencyUrl + "/missing");
  await expect(page.getByRole("alert")).toContainText("This server has no board endpoint");
  await page.goto(harness.url);
  await expect(row).toBeVisible();
  await expect(page.getByLabel(/^Agency ticket \d+/)).toHaveCount(0);
  await expect(page.getByRole("alert")).toHaveCount(0);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await connect(harness.agencyUrl);
  await page.goto(harness.url);
  await expect(row.getByLabel(`Agency ticket ${ticket.id}`, { exact: true })).toBeVisible({ timeout: 15_000 });
  await testInfo.attach("sidebar-done", { body: await page.screenshot(), contentType: "image/png" });
});
