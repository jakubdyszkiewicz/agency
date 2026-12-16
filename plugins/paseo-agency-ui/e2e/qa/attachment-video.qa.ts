import { test, expect, openProject, recordWebm } from "../fixture";

// Records the Agency UI playing a recorded QA video: the evidence for the change
// that added the player. Run it with
//   mise run ui:qa:record -- e2e/qa/attachment-video.qa.ts
// The recording of this page is saved as qa-results/**/video.webm.
test("a QA video plays inline in the Agency UI", async ({ page, browser, harness }, testInfo) => {
  const seeded = await harness.api("/api/v1/tickets", {
    project: "board-e2e", workflow: "feature", title: "Check the QA video player", description: "Watch the recorded flow before accepting.",
  });
  expect(seeded.status).toBe(201);
  const id = seeded.body.id;
  // The flow an agent would record: open the board and a ticket.
  const recording = await recordWebm(browser, harness.url, testInfo.outputPath("recording"), async inner => {
    await inner.getByRole("button", { name: "Agency UI", exact: true }).click();
    await openProject(inner, "board-e2e");
    await inner.waitForTimeout(1000);
    await inner.getByRole("button", { name: `Open ticket ${id}: Check the QA video player`, exact: true }).click();
    await inner.waitForTimeout(2000);
  }, { width: 960, height: 540 });
  await harness.upload(id, { name: "qa-flow.webm", mimeType: "video/webm", buffer: recording }, "backlog");
  await harness.upload(id, {
    name: "qa-flow.md", mimeType: "text/markdown",
    buffer: Buffer.from("1. Open the Agency UI and pick the project.\n2. Open the ticket.\n3. Open the file list and preview the video.\n"),
  }, "backlog");

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await openProject(page, "board-e2e");
  await page.waitForTimeout(1000);
  await page.getByRole("button", { name: `Open ticket ${id}: Check the QA video player`, exact: true }).click();
  await expect(page.getByRole("button", { name: "Preview qa-flow.webm" })).toBeVisible();
  await page.waitForTimeout(1500);
  await page.getByRole("button", { name: "Preview qa-flow.webm" }).click();

  const video = page.getByLabel("Video qa-flow.webm");
  await expect(video).toBeVisible();
  await expect(page.getByText("How to test")).toBeVisible();
  await page.waitForTimeout(1500);
  type Player = { duration: number; currentTime: number; muted: boolean; play(): Promise<void>; pause(): void };
  await video.evaluate((element: Player) => { element.muted = true; return element.play(); });
  await expect.poll(() => video.evaluate((element: Player) => element.currentTime), { timeout: 10_000 }).toBeGreaterThan(1.5);
  await video.evaluate((element: Player) => { element.currentTime = element.duration * 0.8; });
  await page.waitForTimeout(2500);
  await video.evaluate((element: Player) => element.pause());
  await page.waitForTimeout(1500);
});
