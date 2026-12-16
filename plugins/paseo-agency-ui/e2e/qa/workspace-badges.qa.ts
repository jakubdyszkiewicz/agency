import path from "node:path";
import { writeFile } from "node:fs/promises";
import { test, expect, poll, connectionField, recordWebm, type Harness } from "../fixture";
import type { Page } from "@playwright/test";

// Records the Agency badges on real Paseo sidebar rows: several tickets in
// different states at once, then one ticket changing as it is transitioned.
// Run it with
//   mise run ui:qa:record -- e2e/qa/workspace-badges.qa.ts
// The clip is saved as qa-results/**/recording/qa-flow.webm and the
// screenshots as qa-results/**/badges-*.png.
test("workspace rows show each ticket's stage and state as it moves", async ({ page, browser, harness }, testInfo) => {
  test.setTimeout(300_000);
  // A project whose agent streams for a minute, so its ticket stays "working".
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = "badges-qa";
  config.spec.repository = "github.com/acme/badges-qa";
  config.spec.agents = [{ name: "developer", provider: { kind: "mock", mock: { model: "one-minute-stream", mode: "load-test" } } }];
  const configFile = path.posix.join(harness.root, "badges-qa-workflow.json");
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);

  const create = async (project: string, title: string) =>
    JSON.parse((await harness.command("ticket", "create", "--project", project, "--workflow", "feature", "--title", title, "-o", "json")).stdout) as { id: number };
  const transition = (id: number) => harness.command("ticket", "transition", String(id), "-o", "json").then(() => "", e => String(e.stdout) + String(e.stderr));

  // Done: through both stages and the human gate.
  const done = await create("board-e2e", "Finished ticket");
  await harness.command("ticket", "dispatch", String(done.id), "-o", "json");
  await transition(done.id);
  expect(await transition(done.id)).toContain("waiting_for_human");
  await accept(harness, done.id);
  await transition(done.id);
  // Needs you: waiting for the admin's acceptance of implement.
  const gated = await create("board-e2e", "Ticket waiting for acceptance");
  await harness.command("ticket", "dispatch", String(gated.id), "-o", "json");
  await transition(gated.id);
  expect(await transition(gated.id)).toContain("waiting_for_human");
  // Working: the one-minute agent is still streaming.
  const working = await create("badges-qa", "Ticket being designed");
  await harness.command("ticket", "dispatch", String(working.id), "-o", "json");

  // Connect the plugin to this stack's Agency server; the setting is saved on the daemon.
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await (await connectionField(page)).fill(harness.agencyUrl);
  await page.getByLabel("Agency admin token").fill(harness.token);
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(page.getByRole("button", { name: "New ticket", exact: true })).toBeEnabled();

  const shot = async (inner: Page, name: string) => {
    const file = testInfo.outputPath(`badges-${name}.png`);
    await inner.screenshot({ path: file, clip: { x: 0, y: 0, width: 420, height: 720 } });
    await testInfo.attach(`badges-${name}`, { path: file, contentType: "image/png" });
  };
  const row = (inner: Page, id: number, title: string) => inner.getByRole("button", { name: new RegExp(`^Agency #${id}: ${title}`) });

  const video = await recordWebm(browser, harness.url, testInfo.outputPath("recording"), async inner => {
    const active = row(inner, working.id, "Ticket being designed");
    await expect(active.getByText(`#${working.id} design`, { exact: true })).toBeVisible({ timeout: 20_000 });
    await expect(active.getByText("working", { exact: true })).toBeVisible();
    await expect(row(inner, gated.id, "Ticket waiting for acceptance").getByText("needs you", { exact: true })).toBeVisible();
    await expect(row(inner, done.id, "Finished ticket").getByText("done", { exact: true })).toBeVisible();
    await inner.waitForTimeout(2500);
    await shot(inner, "1-states");

    // Leave design while the agent works: the row follows without a reload.
    await transition(working.id);
    await expect(active.getByText(`#${working.id} implement`, { exact: true })).toBeVisible({ timeout: 15_000 });
    await expect(active.getByText("working", { exact: true })).toBeVisible();
    await inner.waitForTimeout(2500);
    await shot(inner, "2-implement");

    // Leaving implement waits for the admin: the state turns to "needs you".
    expect(await transition(working.id)).toContain("waiting_for_human");
    await expect(active.getByText("needs you", { exact: true })).toBeVisible({ timeout: 15_000 });
    await inner.waitForTimeout(2500);
    await shot(inner, "3-needs-you");
  }, { width: 1280, height: 720 });
  await writeFile(testInfo.outputPath("workspace-badges.webm"), video);
});

async function accept(harness: Harness, id: number) {
  const gate = (await harness.api(`/api/v1/tickets/${id}`)).body.human_gates[0];
  expect((await harness.api(`/api/v1/tickets/${id}/accept`, { approval_id: gate.id })).status).toBeLessThan(300);
  await poll(() => harness.api(`/api/v1/tickets/${id}`), r => r.body.human_gates?.[0]?.wakeup?.status === "sent", 45_000);
}
