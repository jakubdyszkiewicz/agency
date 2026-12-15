import { test, expect, recordWebm, poll, isolatedEndpoint, connectionField, openProject, type Harness } from "./fixture";
import path from "node:path";

test("create, dispatch, open thread, approve and archive a real Paseo workspace", async ({
  page,
  harness,
}, testInfo) => {
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await expect(await connectionField(page)).toHaveValue(harness.agencyUrl);
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await page.getByRole("button", { name: "New ticket", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "Create ticket", exact: true }),
  ).toBeDisabled();
  await page
    .getByLabel("Ticket title", { exact: true })
    .fill("Workflow integration test");
  await page
    .getByLabel("Ticket description", { exact: true })
    .fill(
      "Test ticket: exercise the board, dispatch, verification, human gate and archive.",
    );
  await page
    .getByRole("button", { name: "Create ticket", exact: true })
    .click();
  const created = await poll(
    () => harness.api("/api/v1/board"),
    (r) => r.body.tickets.length === 1,
  );
  const ticket = created.body.tickets[0];
  expect(ticket.stage).toBe("backlog");
  await harness.upload(ticket.id, { name: "report.md", mimeType: "text/markdown", buffer: Buffer.from("# Attachment report\n\nEvidence visible.") }, "backlog");
  await expect(page.getByText("report.md", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Preview report.md" }).click();
  await expect(page.getByText("Evidence visible.")).toBeVisible();
  await page.getByRole("button", { name: "Close attachment preview" }).click();
  const downloadPromise = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download report.md" }).click();
  expect((await downloadPromise).suggestedFilename()).toBe("report.md");
  await harness.upload(ticket.id, { name: "screenshot.png", mimeType: "image/png", buffer: Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a5xkAAAAASUVORK5CYII=", "base64") }, "backlog");
  await page.getByRole("button", { name: "Preview screenshot.png" }).click();
  await expect(page.getByLabel("Preview of screenshot.png")).toBeVisible();
  await page.getByRole("button", { name: "Close attachment preview" }).click();
  await page.getByRole("button", { name: "Delete screenshot.png" }).click();
  await page.getByRole("button", { name: "Confirm delete screenshot.png" }).click();
  await expect(page.getByText("screenshot.png", { exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "Delete report.md" }).click();
  await page.getByRole("button", { name: "Keep report.md" }).click();
  await expect(page.getByText("report.md", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Delete report.md" }).click();
  await page.getByRole("button", { name: "Confirm delete report.md" }).click();
  await expect(page.getByText("report.md", { exact: true })).toHaveCount(0);

  await expect(
    page.getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true }).getByText("board-e2e / feature", { exact: true }),
  ).toBeVisible();
  await page
    .getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true })
    .getByRole("button", {
      name: `Dispatch agent for ticket ${ticket.id}`,
      exact: true,
    })
    .click();
  const claimed = await poll(
    () => harness.api(`/api/v1/tickets/${ticket.id}`),
    (r) => !!r.body.agent,
    60_000,
  );
  const agent = claimed.body.agent;
  expect(agent.workspace_id).toBeTruthy();
  const workspaces = await harness.paseo("workspace", "ls", "--background");
  const workspace = workspaces.find(
    (w: any) => w.workspaceId === agent.workspace_id,
  );
  expect(workspace.cwd).not.toBe(path.posix.join(harness.root, "project"));
  const inspected = await harness.paseo("inspect", agent.agent_id);
  expect(inspected.Provider).toBe("mock");
  await page
    .getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true })
    .getByRole("button", {
      name: `Open agent thread for ticket ${ticket.id}`,
      exact: true,
    })
    .click();
  await expect(page).toHaveURL(new RegExp(`/workspace/${agent.workspace_id}$`));
  await expect(
    page
      .getByText(
        "Test ticket: exercise the board, dispatch, verification, human gate and archive.",
        { exact: false },
      )
      .first(),
  ).toBeVisible();

  // Paseo's mock streams events, not shell commands. Drive the real CLI explicitly.
  const transition = async (to: string) =>
    harness.command(
      "ticket",
      "transition",
      String(ticket.id),
      "-o",
      "json",
    );
  await transition("implement");
  let waiting = "";
  try {
    await transition("done");
  } catch (e: any) {
    waiting = e.stdout + e.stderr;
  }
  expect(waiting).toContain("waiting_for_human");
  const gated = (await harness.api(`/api/v1/tickets/${ticket.id}`)).body;
  expect(gated.stage).toBe("implement");
  const gate = gated.human_gates[0];
  expect(gate.status).toBe("pending");
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(
    page.getByText("Waiting for your acceptance", { exact: true }),
  ).toBeVisible();
  // Acceptance needs the ticket details, so it is offered only in the dialog.
  await expect(page.getByRole("button", { name: `Accept stage for ticket ${ticket.id}`, exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: `Open ticket ${ticket.id}: ${ticket.title}`, exact: true }).click();
  // The stepper switches the details to another stage; the acceptance banner belongs to the current one.
  const details = page.getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true });
  await expect(details.getByText("Waiting for your acceptance", { exact: true })).toBeVisible();
  await page.getByRole("tab", { name: "design stage", exact: true }).click();
  await expect(page.getByRole("tab", { name: "design stage", exact: true })).toHaveAttribute("aria-selected", "true");
  await expect(details.getByText("Waiting for your acceptance", { exact: true })).toHaveCount(0);
  await page.getByRole("tab", { name: "implement stage", exact: true }).click();
  await expect(details.getByText("Waiting for your acceptance", { exact: true })).toBeVisible();
  await page
    .getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true })
    .getByRole("button", {
      name: `Accept stage for ticket ${ticket.id}`,
      exact: true,
    })
    .click();
  const accepted = await poll(
    () => harness.api(`/api/v1/tickets/${ticket.id}`),
    (r) => r.body.human_gates?.[0]?.wakeup?.status === "sent",
    45_000,
  );
  expect(accepted.body.stage).toBe("implement");
  expect(accepted.body.human_gates[0].accepted_at).toBeTruthy();
  // Do not advance until the real Paseo timeline contains Agency's actual wake-up.
  const timeline = await poll(
    () => harness.paseo("logs", agent.agent_id, "--tail", "100"),
    (r) =>
      JSON.stringify(r).includes(`Agency human approval ${gate.id} was accepted`),
  );
  await testInfo.attach("approval-wakeup", {
    body: JSON.stringify(timeline, null, 2),
    contentType: "application/json",
  });
  await transition("done");
  await page.keyboard.press("Escape");
  await openProject(page, "board-e2e");
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(
    page.getByRole("button", {
      name: `Archive ticket ${ticket.id}`,
      exact: true,
    }),
  ).toBeVisible();
  await page
    .getByRole("button", { name: `Archive ticket ${ticket.id}`, exact: true })
    .click();
  await expect(
    page.getByText(
      `Ticket #${ticket.id} archived. Its Paseo workspace was archived.`,
      { exact: true },
    ),
  ).toBeVisible();
  await expect(
    page.getByRole("button", {
      name: `Open ticket ${ticket.id}: ${ticket.title}`,
      exact: true,
    }),
  ).toHaveCount(0);
  expect((await harness.api("/api/v1/board")).body.tickets).toHaveLength(0);
  const active = await harness.paseo("workspace", "ls", "--background");
  expect(active.some((w: any) => w.workspaceId === agent.workspace_id)).toBe(
    false,
  );
  // Check the rendered sidebar too, so archive regressions cannot hide behind the API.
  await expect(
    page.getByText(`Agency #${ticket.id}: ${ticket.title}`, { exact: true }),
  ).toHaveCount(0);
  await page
    .getByTestId("plugin-surface-body").getByRole("button", { name: "Archived", exact: true })
    .click();
  await page
    .getByRole("button", {
      name: `Open ticket ${ticket.id}: ${ticket.title}`,
      exact: true,
    })
    .click();
  await expect(page.getByText("Archived tickets are read-only", { exact: false })).toBeVisible();
  await expect(
    page.getByRole("button", {
      name: `Archive ticket ${ticket.id}`,
      exact: true,
    }),
  ).toHaveCount(0);
});

test("attachment gallery and full-window previews stay usable on desktop and mobile", async ({ page, harness }, testInfo) => {
  const seeded = await harness.api("/api/v1/tickets", {
    project: "board-e2e", workflow: "feature", title: "Review UI screenshots", description: "Review screenshots and the testing report before accepting.",
  });
  expect(seeded.status).toBe(201);
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await openProject(page, "board-e2e");
  const image = await page.screenshot();
  await page.getByRole("button", { name: `Open ticket ${seeded.body.id}: Review UI screenshots`, exact: true }).click();
  // The board does not upload; files arrive through the API while the details are open.
  await expect(page.getByRole("button", { name: "Add attachments" })).toHaveCount(0);
  for (const file of [
    { name: "desktop-en.png", mimeType: "image/png", buffer: image },
    { name: "mobile-en.png", mimeType: "image/png", buffer: image },
    { name: "mobile-pl.png", mimeType: "image/png", buffer: image },
    { name: "testing.md", mimeType: "text/markdown", buffer: Buffer.from("# Testing report\n\nAll acceptance criteria passed.\n\n<img src=x onerror=alert(1)>") },
  ]) await harness.upload(seeded.body.id, file, "backlog");
  await expect(page.getByLabel("Thumbnail of mobile-pl.png")).toBeVisible();
  await expect(page.getByRole("button", { name: "Preview testing.md" })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath("attachment-gallery-desktop.png") });
  await page.getByRole("button", { name: "Preview desktop-en.png" }).click();
  const preview = page.getByLabel("Preview of desktop-en.png");
  await expect(preview).toBeVisible();
  expect((await preview.boundingBox())!.width).toBeGreaterThan(1200);
  await page.getByRole("button", { name: "Zoom in on image" }).click();
  await expect(page.getByRole("button", { name: "Fit image to window" })).toBeVisible();
  await page.getByRole("button", { name: "Fit image to window" }).click();
  await page.getByRole("button", { name: "Next attachment" }).click();
  await expect(page.getByLabel("Preview of mobile-en.png")).toBeVisible();
  // Arrow keys move between attachments.
  await page.keyboard.press("ArrowRight");
  await expect(page.getByLabel("Preview of mobile-pl.png")).toBeVisible();
  await page.keyboard.press("ArrowLeft");
  await expect(page.getByLabel("Preview of mobile-en.png")).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath("attachment-viewer-desktop.png") });
  await page.getByRole("button", { name: "Close attachment preview" }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("button", { name: "Preview mobile-pl.png" }).click();
  await expect(page.getByLabel("Preview of mobile-pl.png")).toBeVisible();
  expect((await page.getByLabel("Preview of mobile-pl.png").boundingBox())!.width).toBeLessThanOrEqual(390);
  await expect(page.getByRole("button", { name: "Close attachment preview" })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath("attachment-viewer-mobile.png") });
  await page.getByRole("button", { name: "Close attachment preview" }).click();
  await page.getByRole("button", { name: "Preview testing.md" }).click();
  await expect(page.getByText("All acceptance criteria passed.")).toBeVisible();
  await expect(page.locator('img[src="x"]')).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "Close attachment preview" })).toHaveCount(0);
  // Escape in a preview leaves the ticket open.
  await expect(page.getByRole("button", { name: "Close ticket", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Preview testing.md" }).click();
  await expect(page.getByText("All acceptance criteria passed.")).toBeVisible();
  await page.getByRole("button", { name: "Close attachment preview" }).click();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "Close ticket", exact: true })).toHaveCount(0);
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.getByRole("button", { name: `Open ticket ${seeded.body.id}: Review UI screenshots`, exact: true }).click();
  await expect(page.getByRole("button", { name: "Close ticket", exact: true })).toBeVisible();
  // The open ticket is part of the URL, so the link reopens it.
  await expect(page).toHaveURL(new RegExp(`[?&]param\\.ticket=${seeded.body.id}(&|$)`));
  await page.reload();
  await expect(page.getByRole("dialog", { name: `#${seeded.body.id} Review UI screenshots`, exact: true })).toBeVisible();
  await page.mouse.click(10, 500);
  await expect(page.getByRole("button", { name: "Close ticket", exact: true })).toHaveCount(0);
  await expect(page).not.toHaveURL(/param\.ticket=/);
});

// The part of a <video> the test reads; the project's TypeScript has no DOM library.
type PlayerElement = {
  currentSrc: string; duration: number; currentTime: number; paused: boolean; controls: boolean; muted: boolean;
  seekable: { length: number; end(index: number): number };
  play(): Promise<void>; pause(): void;
  addEventListener(type: "seeked", listener: () => void, options?: { once: boolean }): void;
};

test("plays a recorded QA video inline and seeks it", async ({ page, browser, harness }, testInfo) => {
  const seeded = await harness.api("/api/v1/tickets", { project: "board-e2e", workflow: "feature", title: "Watch the QA video", description: "Watch the recording before accepting." });
  expect(seeded.status).toBe(201);
  const id = seeded.body.id;
  const webm = await recordWebm(browser, harness.url, testInfo.outputPath("recording"));
  expect(webm.subarray(0, 4).toString("hex")).toBe("1a45dfa3");
  await harness.upload(id, { name: "qa-flow.webm", mimeType: "video/webm", buffer: webm }, "backlog");
  await harness.upload(id, { name: "qa-flow.md", mimeType: "text/markdown", buffer: Buffer.from("1. Open the board.\n2. Look at the header.\n") }, "backlog");
  // The EBML magic passes the server's check; the rest is not video.
  await harness.upload(id, { name: "broken.webm", mimeType: "video/webm", buffer: Buffer.concat([Buffer.from("1a45dfa3", "hex"), Buffer.from("this is not a video")]) }, "backlog");
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await openProject(page, "board-e2e");
  await page.getByRole("button", { name: `Open ticket ${id}: Watch the QA video`, exact: true }).click();
  await expect(page.getByRole("button", { name: "Preview qa-flow.webm" })).toBeVisible();
  await page.getByRole("button", { name: "Preview qa-flow.webm" }).click();
  const video = page.getByLabel("Video qa-flow.webm");
  // The player is shown once the whole file has loaded and its duration is known.
  await expect(video).toBeVisible();
  await expect(page.getByText("How to test")).toBeVisible();
  await expect(page.getByText("Look at the header.")).toBeVisible();
  const state = () => video.evaluate((element: PlayerElement) => ({
    src: element.currentSrc, duration: element.duration, currentTime: element.currentTime, paused: element.paused,
    seekableEnd: element.seekable.length ? element.seekable.end(0) : -1, controls: element.controls,
  }));
  const loaded = await state();
  expect(loaded.src).toMatch(/^blob:/);
  expect(loaded.controls).toBe(true);
  expect(Number.isFinite(loaded.duration)).toBe(true);
  expect(loaded.duration).toBeGreaterThan(1);
  expect(loaded.seekableEnd).toBeCloseTo(loaded.duration, 1);
  await page.screenshot({ path: testInfo.outputPath("video-player-desktop.png") });
  await video.evaluate((element: PlayerElement) => { element.muted = true; return element.play(); });
  await expect.poll(async () => (await state()).currentTime, { timeout: 10_000 }).toBeGreaterThan(0.5);
  await video.evaluate((element: PlayerElement) => element.pause());
  // Seeking works from the loaded blob, with no request to the server.
  const target = loaded.duration / 2;
  const seeked = await video.evaluate((element: PlayerElement, time: number) => new Promise<number>(resolve => {
    const started = performance.now();
    element.addEventListener("seeked", () => resolve(performance.now() - started), { once: true });
    element.currentTime = time;
  }), target);
  expect(seeked).toBeLessThan(500);
  expect(Math.abs((await state()).currentTime - target)).toBeLessThan(0.5);
  // The arrow keys seek inside the focused player instead of changing attachment.
  await video.focus();
  await page.keyboard.press("ArrowRight");
  await expect(page.getByLabel("Video qa-flow.webm")).toBeVisible();
  // At phone width the player fits the window.
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(video).toBeVisible();
  expect((await video.boundingBox())!.width).toBeLessThanOrEqual(390);
  await page.screenshot({ path: testInfo.outputPath("video-player-mobile.png") });
  await page.setViewportSize({ width: 1280, height: 800 });
  // A file that is not playable says so and keeps the download action.
  await page.getByRole("button", { name: "Close attachment preview" }).click();
  await page.getByRole("button", { name: "Preview broken.webm" }).click();
  await expect(page.getByText("This browser can't play this video.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Download preview broken.webm" })).toBeVisible();
});

test("connection validation, search and saved dispatch settings", async ({
  page,
  harness,
}) => {
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await page
    .getByRole("button", { name: "Agency settings", exact: true })
    .click();
  await page.getByLabel("Dispatch base branch").fill("");
  await expect(
    page.getByRole("button", { name: "Save settings", exact: true }),
  ).toBeDisabled();
  await page.getByLabel("Dispatch base branch").fill("main");
  await page
    .getByRole("button", { name: "Save settings", exact: true })
    .click();
  // Saving closes the dialog; wait for it so connectionField does not fill the
  // closing dialog's form, whose Connect button detaches mid-click.
  await expect(page.getByLabel("Dispatch base branch")).toBeHidden();
  await (await connectionField(page)).fill("not-a-url");
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText(
    "Enter an absolute Agency server URL",
  );
  await (await connectionField(page)).fill(harness.agencyUrl);
  await page.getByLabel("Agency admin token").fill(harness.token);
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "New ticket", exact: true }),
  ).toBeEnabled();
  await (await connectionField(page)).fill(harness.agencyUrl + "/missing");
  await page.getByLabel("Agency admin token").fill(harness.token);
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText(
    "This server has no board endpoint",
  );
  await (await connectionField(page)).fill(harness.agencyUrl);
  await page.getByLabel("Agency admin token").fill(harness.token);
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  const seeded = await harness.api("/api/v1/tickets", {
    project: "board-e2e",
    workflow: "feature",
    title: "Searchable ticket",
    description: "needle-in-description",
  });
  expect(seeded.status).toBe(201);
  await openProject(page, "board-e2e");
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  const card = page.getByRole("button", {
    name: `Open ticket ${seeded.body.id}: Searchable ticket`,
    exact: true,
  });
  await expect(card).toBeVisible();
  await page.getByLabel("Search tickets").fill("needle-in-description");
  await expect(card).toBeVisible();
  await page.getByLabel("Search tickets").fill("nothing-matches-this-search");
  await expect(page.getByRole("button", { name: /Open ticket/ })).toHaveCount(
    0,
  );
  // The selected project is part of the screen URL, so it survives reloads and can be linked.
  await expect(page).toHaveURL(/[?&]param\.project=board-e2e(&|$)/);
  await page.reload();
  await expect(page.getByRole("button", { name: "Select project", exact: true })).toHaveText("board-e2e");
  await expect(await connectionField(page)).toHaveValue(harness.agencyUrl);
});

test("isolation guard rejects normal daemons and Agency servers", async () => {
  for (const url of [
    "http://127.0.0.1:6767",
    "ws://localhost:6768",
    "http://127.0.0.1:8080",
    "https://example.com:54321",
  ]) {
    expect(() => isolatedEndpoint(url, [54321])).toThrow(
      "Refusing non-test endpoint",
    );
  }
});

test("automatically creates a second agent and resumes both named sessions", async ({page,harness}) => {
  const config=(await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project="handoff-e2e";
  config.spec.agents=[
    {name:"developer",provider:{kind:"mock",mock:{model:"e2e-fast-stream",mode:"load-test"}},prompt:"Developer standing instructions."},
    {name:"tester",provider:{kind:"mock",mock:{model:"e2e-fast-stream",mode:"load-test"}},prompt:"Independent tester standing instructions."},
  ];
  config.spec.workflows={
    feature:{
      stages:[
        {name:"design",agent:"developer",prompt:"Design the handoff test."},
        {name:"implement",agent:"developer",prompt:"Implement the handoff test."},
        {name:"testing",agent:"tester",prompt:"DESTINATION-TESTER-PROMPT: inspect the submitted implementation."},
        {name:"rework",agent:"developer"},
        {name:"retesting",agent:"tester"},
      ],
    },
  };
  const configFile=path.posix.join(harness.root,"handoff-workflow.json");
  await harness.writeFile(configFile,JSON.stringify(config));
  await harness.command("apply","-f",configFile);
  const ticket=JSON.parse((await harness.command("ticket","create","--project","handoff-e2e","--workflow","feature","--title","Two named agents","-o","json")).stdout);
  await harness.command("ticket","dispatch",String(ticket.id),"-o","json");
  const initial=(await harness.api(`/api/v1/tickets/${ticket.id}`)).body;
  const developer=initial.agent.agent_id;
  const transition=async(to:string)=>JSON.parse((await harness.command("ticket","transition",String(ticket.id),"-o","json")).stdout);
  expect((await transition("implement")).agent.agent_id).toBe(developer);
  const source=await harness.paseo("inspect",developer);
  const yielded=await transition("testing");
  expect(yielded.next_action).toBe("yield");
  expect(yielded.prompt).toBeUndefined();
  expect(yielded.next_stages).toBeUndefined();
  const assigned=await poll(()=>harness.api(`/api/v1/tickets/${ticket.id}`),r=>r.body.handoff?.status==="sent",60_000);
  const tester=assigned.body.agent.agent_id;
  expect(tester).not.toBe(developer);
  expect(assigned.body.agent.name).toBe("tester");
  expect(assigned.body.agent.workspace_id).toBe(initial.agent.workspace_id);
  expect(assigned.body.agents).toHaveLength(2);
  expect(assigned.body.prompt).toContain("DESTINATION-TESTER-PROMPT");
  const inspected=await harness.paseo("inspect",tester);
  expect(inspected.ParentAgentId).toBeNull();
  expect(inspected.Cwd).toBe(source.Cwd);

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await page.getByText("Two named agents",{exact:true}).click();
  const dialog=page.getByRole("dialog",{name:`#${ticket.id} Two named agents`,exact:true});
  await expect(dialog.getByText("AGENTS",{exact:true})).toBeVisible();
  await expect(dialog.getByRole("button",{name:`Open developer agent for ticket ${ticket.id}`})).toBeVisible();
  await expect(dialog.getByRole("button",{name:`Open tester agent for ticket ${ticket.id}`})).toBeVisible();
  await dialog.getByRole("button",{name:`Open tester agent for ticket ${ticket.id}`}).click();
  await expect(page.getByText("DESTINATION-TESTER-PROMPT",{exact:false}).first()).toBeVisible();

  expect((await transition("rework")).next_action).toBe("yield");
  const back=await poll(()=>harness.api(`/api/v1/tickets/${ticket.id}`),r=>r.body.handoff?.status==="sent" && r.body.agent.agent_id===developer,60_000);
  expect(back.body.agent.name).toBe("developer");
  expect((await transition("retesting")).next_action).toBe("yield");
  await poll(()=>harness.api(`/api/v1/tickets/${ticket.id}`),r=>r.body.handoff?.status==="sent" && r.body.agent.agent_id===tester,60_000);
  const sessions=await harness.paseo("ls","--global","--label",`agency-ticket=${ticket.id}`);
  expect(sessions).toHaveLength(2);
});

// Applies a project whose design stage a reviewer agent reviews in one round.
async function applyReviewProject(harness: Harness, project: string) {
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = project;
  config.spec.agents = [
    { name: "developer", provider: { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } }, prompt: "Developer standing instructions." },
    { name: "reviewer", provider: { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } }, prompt: "Reviewer standing instructions." },
  ];
  config.spec.workflows = {
    feature: {
      stages: [
        { name: "design", agent: "developer", prompt: "Design the reviewed change.", verification: { execution: "worker-workspace", review: { maxRounds: 1, reviewers: [{ name: "design-review", agent: "reviewer", prompt: "Check the design." }] } } },
        { name: "implement", agent: "developer", prompt: "Implement it." },
      ],
    },
  };
  const configFile = path.posix.join(harness.root, `${project}-workflow.json`);
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);
}

// Acts as a named agent through the real CLI, with the credentials Agency issues it.
// A failing command fails the test with the CLI's output: Agency refuses an agent
// whose session does not own the ticket (403), and a swallowed refusal would
// surface later as unrelated-looking board state.
async function asAgent(harness: Harness, token: string, ...args: string[]) {
  try { return (await harness.exec("env", `AGENCY_TOKEN=${token}`, "agency", ...args)).stdout; }
  catch (error: any) { throw new Error(`agency ${args.join(" ")} failed: ${error.stdout ?? ""}${error.stderr ?? ""}`); }
}

// Runs a CLI command as a named agent that is expected to fail, and returns its output.
async function asAgentRefused(harness: Harness, token: string, ...args: string[]) {
  try { await harness.exec("env", `AGENCY_TOKEN=${token}`, "agency", ...args); }
  catch (error: any) { return `${error.stdout ?? ""}${error.stderr ?? ""}`; }
  throw new Error(`agency ${args.join(" ")} succeeded; expected it to fail`);
}

// Creates a ticket in a project from applyReviewProject and drives its design review to escalation.
async function escalatedTicket(harness: Harness, project: string, title: string, findings: string[]) {
  const ticket = JSON.parse((await harness.command("ticket", "create", "--project", project, "--workflow", "feature", "--title", title, "-o", "json")).stdout);
  const receipt = JSON.parse((await harness.command("ticket", "dispatch", String(ticket.id), "-o", "json")).stdout);
  await harness.exec("sh", "-c", `cd "$0" && printf '# Design\\n' > design.md && git add -A && git -c user.name=Agency-Test -c user.email=agency-test@example.invalid commit -qm design`, receipt.workspace.directory);
  const developer = harness.agentToken(ticket.id, project, "developer", receipt.dispatch_id);
  expect(await asAgentRefused(harness, developer, "ticket", "transition", String(ticket.id))).toContain("waiting for review");
  const turn = await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.handoff?.purpose === "review_request" && r.body.handoff?.status === "sent", 60_000);
  const reviewer = harness.agentToken(ticket.id, project, "reviewer", turn.body.handoff.id);
  for (const [i, name] of findings.entries()) {
    await asAgent(harness, reviewer, "ticket", "review", "finding", "add", String(ticket.id), "--severity", "blocking", "--file", "design.md", "--line", String(i + 1), "--title", name, "-m", `**${name}** needs work.`);
  }
  expect(await asAgent(harness, reviewer, "ticket", "review", "submit", String(ticket.id), "-m", "Not convinced.", "-o", "json")).toContain('"status":"escalated"');
  return ticket;
}

test("shows a review, its findings and threads, and lets an admin decide escalated findings", async ({ page, harness }) => {
  await applyReviewProject(harness, "review-e2e");
  const first = await escalatedTicket(harness, "review-e2e", "Escalated review", ["No rollback plan", "No metrics", "No limits"]);
  const second = await escalatedTicket(harness, "review-e2e", "Approved by dismissal", ["Too vague"]);

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  const card = page.getByRole("button", { name: `Open ticket ${first.id}: ${first.title}`, exact: true });
  await expect(card).toBeVisible();
  await expect(card.getByText("Review 1/1", { exact: true })).toBeVisible();
  await expect(card.getByText("Review needs your decision", { exact: true })).toBeVisible();
  await card.click();
  const details = page.getByRole("dialog", { name: `#${first.id} ${first.title}`, exact: true });
  await expect(details.getByText("A review needs your decision", { exact: true })).toBeVisible();
  await expect(details.getByText("Round 1/1", { exact: true })).toBeVisible();
  await expect(details.getByText("3 escalated findings need your decision", { exact: true })).toBeVisible();
  await expect(details.getByText("Round 1 verdict (escalated): Not convinced.")).toBeVisible();
  await expect(details.getByRole("button", { name: /^Finding F1: No rollback plan/ })).toBeVisible();
  await expect(details.getByText("design.md:1", { exact: true }).first()).toBeVisible();

  // Uphold one finding with a message, then dismiss the remaining ones at once.
  await details.getByLabel("Message for F1").fill("A rollback plan is required.");
  await details.getByRole("button", { name: "Uphold F1", exact: true }).click();
  await expect(details.getByText("2 escalated findings need your decision", { exact: true })).toBeVisible();
  await expect(details.getByRole("button", { name: /^Finding F1: No rollback plan \(Upheld\)/ })).toBeVisible();
  // Escalated findings open by themselves; the upheld one keeps its thread open.
  await expect(details.getByText("A rollback plan is required.")).toBeVisible();
  await details.getByLabel("Message for all escalated findings").fill("These are out of scope.");
  await details.getByRole("button", { name: "Dismiss all", exact: true }).click();
  await expect(details.getByText("Changes requested", { exact: true }).first()).toBeVisible();
  await expect(details.getByRole("button", { name: /^Finding F2: No metrics \(Dismissed\)/ })).toBeVisible();
  const decided = (await harness.api(`/api/v1/tickets/${first.id}/reviews`)).body[0];
  expect(decided.status).toBe("changes_requested");
  expect(decided.max_rounds).toBe(2);
  expect(decided.findings.map((f: any) => f.status)).toEqual(["upheld", "dismissed", "dismissed"]);
  expect(decided.findings[0].comments.at(-1).actor).toMatch(/^admin\//);

  // Dismissing every finding approves the review.
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: `Open ticket ${second.id}: ${second.title}`, exact: true }).click();
  const other = page.getByRole("dialog", { name: `#${second.id} ${second.title}`, exact: true });
  await other.getByRole("button", { name: "Dismiss F1", exact: true }).click();
  await expect(other.getByText("Approved", { exact: true }).first()).toBeVisible();
  await expect(other.getByRole("button", { name: /^Finding F1: Too vague \(Dismissed\)/ })).toBeVisible();
  expect((await harness.api(`/api/v1/tickets/${second.id}`)).body.review.status).toBe("approved");
});

test("keeps a row's title readable and its chips clear of the other columns at any list width", async ({ page, harness }) => {
  await applyReviewProject(harness, "layout-e2e");
  // An escalated review shows two chips beside the title: "Review 1/1" and "Review needs your decision".
  const ticket = await escalatedTicket(harness, "layout-e2e", "A ticket title long enough to need truncation beside its chips in the list", ["Unclear"]);
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  const card = page.getByRole("button", { name: `Open ticket ${ticket.id}: ${ticket.title}`, exact: true });
  const title = card.getByText(ticket.title, { exact: true });
  // A chip is the bordered box around its label.
  const chips = ["Review 1/1", "Review needs your decision"].map(label => card.getByText(label, { exact: true }).locator(".."));
  const firstSegment = card.getByLabel("design", { exact: true });
  await expect(chips[1]).toBeVisible();

  type Box = { x: number; y: number; width: number; height: number };
  const box = async (locator: typeof card) => (await locator.boundingBox())!;
  const overlap = (a: Box, b: Box) => a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
  // The board's own width selects its layout, and Paseo's sidebar takes part of the window. Size
  // the window so the board gets the given width; the list pads by 28px when wide and 16px when narrow.
  const pad = (width: number) => width >= 820 ? 28 : 16;
  const window0 = page.viewportSize()!, sidebar = window0.width - (await box(card)).width - 2 * pad(window0.width);
  const showBoard = async (width: number) => {
    await page.setViewportSize({ width: Math.round(sidebar + width), height: window0.height });
    await expect.poll(async () => Math.round((await box(card)).width)).toBe(Math.round(width - 2 * pad(width)));
  };

  // Just above the wide breakpoint (820px) the title and chips share a narrow middle column.
  for (const width of [830, 900, 1000, 1100]) {
    await showBoard(width);
    const row = await box(card), pipeline = await box(firstSegment), name = await box(title);
    expect(pipeline.x, `wide layout at ${width}px: the pipeline sits right of the title`).toBeGreaterThan(name.x);
    expect(name.width, `title width at ${width}px`).toBeGreaterThanOrEqual(120);
    expect(name.x + name.width, `title clear of the pipeline at ${width}px`).toBeLessThanOrEqual(pipeline.x);
    for (const chip of chips) {
      const b = await box(chip);
      expect(b.width, `chip visible at ${width}px`).toBeGreaterThan(0);
      expect(b.x + b.width, `chip clear of the pipeline at ${width}px`).toBeLessThanOrEqual(pipeline.x);
      expect(overlap(b, name), `chip clear of the title at ${width}px`).toBe(false);
      expect(b.y >= row.y && b.y + b.height <= row.y + row.height, `chip inside its row at ${width}px`).toBe(true);
    }
  }

  // The narrow layout stacks the title, the chips and the pipeline.
  await showBoard(700);
  const name = await box(title), pipeline = await box(firstSegment);
  expect(name.width).toBeGreaterThanOrEqual(120);
  for (const chip of chips) {
    const b = await box(chip);
    expect(b.y).toBeGreaterThanOrEqual(name.y + name.height);
    expect(b.y + b.height).toBeLessThanOrEqual(pipeline.y);
  }
});

test("shows the stage agent's decisions on the suggestions of an approved review", async ({ page, harness }) => {
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = "decision-e2e";
  config.spec.agents = [
    { name: "developer", provider: { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } }, prompt: "Developer standing instructions." },
    { name: "reviewer", provider: { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } }, prompt: "Reviewer standing instructions." },
  ];
  config.spec.workflows = {
    feature: {
      stages: [
        { name: "design", agent: "developer", prompt: "Design the reviewed change.", verification: { execution: "worker-workspace", review: { maxRounds: 3, reviewers: [{ name: "design-review", agent: "reviewer", prompt: "Check the design." }] } } },
        { name: "implement", agent: "developer", prompt: "Implement it." },
      ],
    },
  };
  const configFile = path.posix.join(harness.root, "decision-workflow.json");
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);
  const ticket = JSON.parse((await harness.command("ticket", "create", "--project", "decision-e2e", "--workflow", "feature", "--title", "Decided suggestions", "-o", "json")).stdout);
  const receipt = JSON.parse((await harness.command("ticket", "dispatch", String(ticket.id), "-o", "json")).stdout);
  await harness.exec("sh", "-c", `cd "$0" && printf '# Design\\n' > design.md && git add -A && git -c user.name=Agency-Test -c user.email=agency-test@example.invalid commit -qm design`, receipt.workspace.directory);
  const developer = harness.agentToken(ticket.id, "decision-e2e", "developer", receipt.dispatch_id);
  expect(await asAgentRefused(harness, developer, "ticket", "transition", String(ticket.id))).toContain("waiting for review");
  const turn = await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.handoff?.purpose === "review_request" && r.body.handoff?.status === "sent", 60_000);
  const reviewer = harness.agentToken(ticket.id, "decision-e2e", "reviewer", turn.body.handoff.id);
  for (const name of ["Add a diagram", "Name the limit", "Link the glossary"]) {
    await asAgent(harness, reviewer, "ticket", "review", "finding", "add", String(ticket.id), "--severity", "suggestion", "--title", name, "-m", `Consider: ${name}.`);
  }
  expect(await asAgent(harness, reviewer, "ticket", "review", "submit", String(ticket.id), "-m", "Fine.", "-o", "json")).toContain('"status":"approved"');
  const id = String(ticket.id);
  // The developer's credential works only while its session owns the ticket. Agency binds it again when it delivers the review result.
  await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.handoff?.purpose === "review_result" && r.body.handoff?.status === "sent", 60_000);
  expect(await asAgentRefused(harness, developer, "ticket", "review", "reply", id, "F1", "--declined")).toContain("needs a reason");
  await asAgent(harness, developer, "ticket", "review", "reply", id, "F1", "--declined", "-m", "Out of scope for this ticket.");
  await asAgent(harness, developer, "ticket", "review", "reply", id, "F2", "--applied", "-m", "Added the limit.");

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await page.getByRole("button", { name: `Open ticket ${ticket.id}: ${ticket.title}`, exact: true }).click();
  const details = page.getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true });
  await expect(details.getByText("1 declined", { exact: true })).toBeVisible();
  await expect(details.getByText("1 undecided", { exact: true })).toBeVisible();
  await expect(details.getByRole("button", { name: /^Finding F1: Add a diagram \(Declined\)/ })).toBeVisible();
  await expect(details.getByRole("button", { name: /^Finding F2: Name the limit \(Applied\)/ })).toBeVisible();
  await expect(details.getByRole("button", { name: /^Finding F3: Link the glossary \(Undecided\)/ })).toBeVisible();
  await expect(details.getByText("Declined: Out of scope for this ticket.", { exact: true })).toBeVisible();
  await details.getByRole("button", { name: /^Finding F1:/ }).click();
  await expect(details.getByText(/Stage agent.*declined.*round 1/)).toBeVisible();
  const stored = (await harness.api(`/api/v1/tickets/${ticket.id}/reviews`)).body[0];
  expect(stored.status).toBe("approved");
  expect([stored.declined_suggestions, stored.applied_suggestions, stored.undecided_suggestions]).toEqual([1, 1, 1]);
});

test("starts and stops a project lead, shows its conversation with a worker, and lets an admin answer and message", async ({ page, harness }) => {
  const mock = { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } };
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = "lead-e2e";
  config.spec.agents = [
    { name: "lead", provider: mock, prompt: "Lead standing instructions." },
    { name: "developer", provider: mock, prompt: "Developer standing instructions." },
  ];
  config.spec.lead = { agent: "lead" };
  config.spec.workflows = { feature: { stages: [
    { name: "design", agent: "developer", prompt: "Design it." },
    { name: "implement", agent: "developer", prompt: "Implement it." },
  ] } };
  const configFile = path.posix.join(harness.root, "lead-workflow.json");
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);
  const asAgent = async (token: string, ...args: string[]) => (await harness.exec("env", `AGENCY_TOKEN=${token}`, "agency", ...args)).stdout;

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  // Configuring a lead does not start it; the admin does.
  await openProject(page, "lead-e2e");
  const bar = page.getByLabel("Project lead", { exact: true });
  await expect(bar.getByText("No lead running", { exact: true })).toBeVisible();
  // A project without spec.lead shows no lead UI.
  await openProject(page, "board-e2e");
  await expect(bar).toHaveCount(0);
  await openProject(page, "lead-e2e");
  await expect(bar.getByText("No lead running", { exact: true })).toBeVisible();
  await bar.getByRole("button", { name: "Start lead", exact: true }).click();
  await expect(bar.getByRole("button", { name: "Stop lead", exact: true })).toBeVisible({ timeout: 120_000 });
  await expect(bar.getByRole("button", { name: "Open lead thread", exact: true })).toBeVisible();
  const started = await poll(() => harness.api("/api/v1/projects/lead-e2e/lead"), r => r.body.session?.status === "active", 60_000);
  const lead = harness.leadToken("lead-e2e", "lead", started.body.session.id);

  // The lead grooms and dispatches a ticket; the worker asks it a question and it escalates.
  const ticket = JSON.parse(await asAgent(lead, "ticket", "create", "--workflow", "feature", "--title", "Export saved reports", "--description", "Export as a file.", "-o", "json"));
  const receipt = JSON.parse(await asAgent(lead, "ticket", "dispatch", String(ticket.id), "-o", "json"));
  const worker = harness.agentToken(ticket.id, "lead-e2e", "developer", receipt.dispatch_id);
  await asAgent(worker, "ticket", "question", "ask", String(ticket.id), "-m", "CSV or JSON lines?");
  await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.status === "awaiting_lead");

  await page.getByRole("button", { name: `Open ticket ${ticket.id}: ${ticket.title}`, exact: true }).click();
  const details = page.getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true });
  await expect(details.getByText("the project lead", { exact: true })).toBeVisible();
  const conversation = details.getByLabel("Conversation", { exact: true });
  await expect(conversation.getByText("the developer agent asks", { exact: true })).toBeVisible();
  await expect(conversation.getByText("CSV or JSON lines?", { exact: true }).first()).toBeVisible();

  await asAgent(lead, "ticket", "question", "escalate", String(ticket.id), "Q1", "-m", "Format choice affects customers; your call.");
  await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.question?.status === "escalated");
  await expect(conversation.getByText("Escalated by the lead: Format choice affects customers; your call.").first()).toBeVisible();

  // The admin answers in the board; Agency records it and wakes the worker.
  await conversation.getByLabel("Answer to Q1", { exact: true }).fill("JSON lines.");
  await conversation.getByRole("button", { name: "Send answer to Q1", exact: true }).click();
  const answered = await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.question?.status === "answered");
  expect(answered.body.question.answered_by).toBe("admin/board-e2e");
  await expect(conversation.getByText("Answered by admin board-e2e", { exact: true })).toBeVisible();

  // The admin messages the worker, and the worker replies to the lead.
  await conversation.getByLabel("Message to the worker", { exact: true }).fill("Include a header row.");
  await conversation.getByRole("button", { name: "Send message to the worker", exact: true }).click();
  await poll(() => harness.api(`/api/v1/tickets/${ticket.id}/messages`), r => r.body?.[0]?.status === "delivered", 60_000);
  await expect(conversation.getByText("from admin board-e2e to the developer agent", { exact: true })).toBeVisible();
  await asAgent(worker, "ticket", "message", "send", String(ticket.id), "-m", "Header row added.");
  await poll(() => harness.api(`/api/v1/tickets/${ticket.id}/messages`), r => r.body?.[1]?.direction === "to_lead");
  await expect(conversation.getByText("from the developer agent to the lead", { exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(conversation.getByText("Header row added.", { exact: true })).toBeVisible();

  // Stopping the lead ends its session; the project keeps working without one.
  await page.keyboard.press("Escape");
  await bar.getByRole("button", { name: "Stop lead", exact: true }).click();
  await expect(bar.getByRole("button", { name: "Start lead", exact: true })).toBeVisible({ timeout: 60_000 });
  await expect(bar.getByText("No lead running", { exact: true })).toBeVisible();
  const stopped = await harness.api("/api/v1/projects/lead-e2e/lead");
  expect(stopped.status).toBe(200);
  expect(stopped.body.session).toBeUndefined();
  expect(stopped.body.recent[0].status).toBe("ended");
});

test("shows a ticket's retros oldest first with author and stage, and hides the section without any", async ({ page, harness }) => {
  const mock = { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } };
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = "retro-e2e";
  config.spec.agents = [{ name: "developer", provider: mock, prompt: "Developer standing instructions." }];
  config.spec.workflows = { feature: { stages: [{ name: "design", agent: "developer", prompt: "Design it." }] } };
  const configFile = path.posix.join(harness.root, "retro-workflow.json");
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);
  const create = async (title: string) => JSON.parse((await harness.command("ticket", "create", "--project", "retro-e2e", "--workflow", "feature", "--title", title, "-o", "json")).stdout);
  const ticket = await create("Ticket with retros");
  const quiet = await create("Ticket without retros");
  const receipt = JSON.parse((await harness.command("ticket", "dispatch", String(ticket.id), "-o", "json")).stdout);
  const worker = harness.agentToken(ticket.id, "retro-e2e", "developer", receipt.dispatch_id);
  await harness.exec("env", `AGENCY_TOKEN=${worker}`, "agency", "ticket", "retro", "submit", String(ticket.id), "-m", "The design prompt hides where docs live.");
  await harness.command("ticket", "retro", "submit", String(ticket.id), "-m", "Operator view: the stage was fine.");

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await openProject(page, "retro-e2e");
  await page.getByRole("button", { name: `Open ticket ${ticket.id}: ${ticket.title}`, exact: true }).click();
  const details = page.getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true });
  const retros = details.getByLabel("Retros", { exact: true });
  await expect(retros.getByText("the developer agent", { exact: true })).toBeVisible();
  await expect(retros.getByText("admin board-e2e", { exact: true })).toBeVisible();
  await expect(retros.getByText("The design prompt hides where docs live.", { exact: true })).toBeVisible();
  await expect(retros.getByText("Operator view: the stage was fine.", { exact: true })).toBeVisible();
  await expect(retros.getByText("stage design", { exact: true })).toHaveCount(2);
  const text = await retros.innerText();
  expect(text.indexOf("R1")).toBeGreaterThanOrEqual(0);
  expect(text.indexOf("R1")).toBeLessThan(text.indexOf("R2"));
  expect(text.indexOf("The design prompt")).toBeLessThan(text.indexOf("Operator view"));

  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: `Open ticket ${quiet.id}: ${quiet.title}`, exact: true }).click();
  const quietDetails = page.getByRole("dialog", { name: `#${quiet.id} ${quiet.title}`, exact: true });
  await expect(quietDetails.getByText("Ticket without retros").first()).toBeVisible();
  await expect(quietDetails.getByLabel("Retros", { exact: true })).toHaveCount(0);
});

test("shows the retro requests of a done ticket, warns about a failed one and asks again", async ({ page, harness }) => {
  const mock = { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } };
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = "retro-ask-e2e";
  config.spec.retro = { enabled: true };
  config.spec.agents = [{ name: "developer", provider: mock, prompt: "Developer standing instructions." }, { name: "tester", provider: mock, prompt: "Tester standing instructions." }];
  config.spec.workflows = { feature: { stages: [{ name: "design", agent: "developer", prompt: "Design it." }, { name: "testing", agent: "tester", prompt: "Test it." }] } };
  const configFile = path.posix.join(harness.root, "retro-ask-workflow.json");
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);
  const created = JSON.parse((await harness.command("ticket", "create", "--project", "retro-ask-e2e", "--workflow", "feature", "--title", "Ticket with retro requests", "-o", "json")).stdout);
  const receipt = JSON.parse((await harness.command("ticket", "dispatch", String(created.id), "-o", "json")).stdout);
  await harness.command("ticket", "transition", String(created.id));
  const handed = await poll(() => harness.api(`/api/v1/tickets/${created.id}`), r => r.body.handoff?.status === "sent" && r.body.agent?.name === "tester", 60_000);
  const testerId = handed.body.agent.agent_id;
  // The tester's session disappears, so Agency cannot deliver its retro request.
  await harness.paseo("archive", testerId, "--force");
  await harness.command("ticket", "transition", String(created.id));
  const failed = await poll(() => harness.api(`/api/v1/tickets/${created.id}`), r => r.body.retro_requests?.some((q: any) => q.agent_name === "tester" && q.status === "failed"), 90_000);
  expect(failed.body.stage).toBe("done");
  expect(failed.body.status).toBe("done");
  expect(failed.body.status_reason).toMatch(/^Retro request to the tester agent failed/);
  // The developer's session was asked and answers with its own credential.
  await poll(() => harness.api(`/api/v1/tickets/${created.id}`), r => r.body.retro_requests?.some((q: any) => q.agent_name === "developer" && q.status === "sent"), 60_000);
  const worker = harness.agentToken(created.id, "retro-ask-e2e", "developer", receipt.dispatch_id);
  await harness.exec("env", `AGENCY_TOKEN=${worker}`, "agency", "ticket", "retro", "submit", String(created.id), "-m", "The design prompt hid where docs live.");

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await openProject(page, "retro-ask-e2e");
  await page.getByRole("button", { name: `Open ticket ${created.id}: ${created.title}`, exact: true }).click();
  const details = page.getByRole("dialog", { name: `#${created.id} ${created.title}`, exact: true });
  await expect(details.getByText("A retro request could not be delivered", { exact: true })).toBeVisible();
  const retros = details.getByLabel("Retros", { exact: true });
  const requests = retros.getByLabel("Retro requests", { exact: true });
  await expect(requests.getByText("Agency asked 2 agents for a retro:", { exact: true })).toBeVisible();
  await expect(requests.getByText("the developer agent", { exact: true })).toBeVisible();
  await expect(requests.getByText("answered R1", { exact: true })).toBeVisible();
  await expect(requests.getByText("the tester agent", { exact: true })).toBeVisible();
  await expect(requests.getByText("failed", { exact: true }).first()).toBeVisible();
  await expect(retros.getByText("The design prompt hid where docs live.", { exact: true })).toBeVisible();

  // Ask again resets the failed request: it is retried, and nobody else is asked twice.
  await retros.getByRole("button", { name: `Ask again for the retros of ticket ${created.id}`, exact: true }).click();
  await poll(() => harness.api(`/api/v1/tickets/${created.id}`), r => r.body.retro_requests?.some((q: any) => q.agent_name === "tester" && q.attempts < 3), 30_000);
  const after = (await harness.api(`/api/v1/tickets/${created.id}`)).body;
  expect(after.retro_requests.filter((q: any) => q.agent_name === "developer")).toHaveLength(1);
  expect(after.retro_requests.find((q: any) => q.agent_name === "developer").retros).toEqual(["R1"]);
});

test("blocks archiving a done ticket while its retros are collected and archives anyway after a confirmation", async ({ page, harness }) => {
  const mock = { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } };
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = "retro-archive-e2e";
  config.spec.retro = { enabled: true };
  config.spec.agents = [{ name: "developer", provider: mock, prompt: "Developer standing instructions." }];
  config.spec.workflows = { feature: { stages: [{ name: "design", agent: "developer", prompt: "Design it." }] } };
  const configFile = path.posix.join(harness.root, "retro-archive-workflow.json");
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);
  const finish = async (title: string) => {
    const created = JSON.parse((await harness.command("ticket", "create", "--project", "retro-archive-e2e", "--workflow", "feature", "--title", title, "-o", "json")).stdout);
    const receipt = JSON.parse((await harness.command("ticket", "dispatch", String(created.id), "-o", "json")).stdout);
    await harness.command("ticket", "transition", String(created.id));
    await poll(() => harness.api(`/api/v1/tickets/${created.id}`), r => r.body.stage === "done" && r.body.retro_pending === 1, 60_000);
    return { created, receipt };
  };
  const forced = await finish("Ticket archived anyway");
  const answered = await finish("Ticket archived after its retro");

  // The API refuses without the override and names how to override.
  const refused = await harness.command("ticket", "archive", String(forced.created.id)).then(() => "", (e: any) => String(e.stderr ?? e.message ?? e));
  expect(refused).toContain("--force");

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await openProject(page, "retro-archive-e2e");
  await page.getByRole("button", { name: `Open ticket ${forced.created.id}: ${forced.created.title}`, exact: true }).click();
  const details = page.getByRole("dialog", { name: `#${forced.created.id} ${forced.created.title}`, exact: true });
  await expect(details.getByRole("button", { name: `Collecting retros for ticket ${forced.created.id}`, exact: true })).toBeDisabled();
  await expect(details.getByText("Collecting retros (1 pending)", { exact: true })).toBeVisible();
  await expect(details.getByRole("button", { name: `Archive ticket ${forced.created.id}`, exact: true })).toHaveCount(0);
  await details.getByRole("button", { name: `Archive ticket ${forced.created.id} anyway`, exact: true }).click();
  await details.getByRole("button", { name: `Keep ticket ${forced.created.id}`, exact: true }).click();
  expect((await harness.api(`/api/v1/tickets/${forced.created.id}`)).body.archived_at).toBeUndefined();
  await details.getByRole("button", { name: `Archive ticket ${forced.created.id} anyway`, exact: true }).click();
  await details.getByRole("button", { name: `Confirm archive ticket ${forced.created.id} anyway`, exact: true }).click();
  await poll(() => harness.api(`/api/v1/tickets/${forced.created.id}`), r => !!r.body.archived_at, 60_000);

  // Once the retro arrives, Archive works without the override.
  const worker = harness.agentToken(answered.created.id, "retro-archive-e2e", "developer", answered.receipt.dispatch_id);
  await harness.exec("env", `AGENCY_TOKEN=${worker}`, "agency", "ticket", "retro", "submit", String(answered.created.id), "-m", "The design prompt was fine.");
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await openProject(page, "retro-archive-e2e");
  await page.getByRole("button", { name: `Open ticket ${answered.created.id}: ${answered.created.title}`, exact: true }).click();
  const second = page.getByRole("dialog", { name: `#${answered.created.id} ${answered.created.title}`, exact: true });
  await expect(second.getByRole("button", { name: `Archive ticket ${answered.created.id}`, exact: true })).toBeEnabled();
  await expect(second.getByText("Collecting retros", { exact: false })).toHaveCount(0);
});

test("lists a project's retros newest first, including archived tickets, and opens a ticket from one", async ({ page, harness }) => {
  const mock = { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } };
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = "project-retro-e2e";
  config.spec.agents = [{ name: "developer", provider: mock, prompt: "Developer standing instructions." }];
  config.spec.workflows = { feature: { stages: [{ name: "design", agent: "developer", prompt: "Design it." }] } };
  const configFile = path.posix.join(harness.root, "project-retro-workflow.json");
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);
  const create = async (title: string) => JSON.parse((await harness.command("ticket", "create", "--project", "project-retro-e2e", "--workflow", "feature", "--title", title, "-o", "json")).stdout);
  const active = await create("Active ticket with a worker retro");
  const old = await create("Archived ticket with an admin retro");
  const receipt = JSON.parse((await harness.command("ticket", "dispatch", String(active.id), "-o", "json")).stdout);
  const worker = harness.agentToken(active.id, "project-retro-e2e", "developer", receipt.dispatch_id);
  await harness.exec("env", `AGENCY_TOKEN=${worker}`, "agency", "ticket", "retro", "submit", String(active.id), "-m", "WORKER-RETRO the design prompt hides where docs live.");
  await new Promise(resolve => setTimeout(resolve, 1100));
  await harness.command("ticket", "retro", "submit", String(old.id), "-m", "ADMIN-RETRO the operator view.");
  await harness.command("ticket", "archive", String(old.id));

  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await openProject(page, "project-retro-e2e");
  const section = page.getByRole("button", { name: "Retros", exact: true });
  await expect(page.getByText("ADMIN-RETRO the operator view.")).toHaveCount(0);
  await section.click();

  const admin = page.getByLabel(`Retro R1 of ticket ${old.id}`, { exact: true });
  const workerEntry = page.getByLabel(`Retro R1 of ticket ${active.id}`, { exact: true });
  await expect(admin).toBeVisible();
  await expect(admin.getByText(`#${old.id} ${old.title}`, { exact: true })).toBeVisible();
  await expect(admin.getByText("archived", { exact: true })).toBeVisible();
  await expect(admin.getByText("admin board-e2e", { exact: true })).toBeVisible();
  await expect(admin.getByText("stage backlog", { exact: true })).toBeVisible();
  await expect(admin.getByText("ADMIN-RETRO the operator view.", { exact: true })).toBeVisible();
  await expect(workerEntry.getByText("the developer agent", { exact: true })).toBeVisible();
  await expect(workerEntry.getByText("archived", { exact: true })).toHaveCount(0);
  const text = await page.locator("body").innerText();
  expect(text.indexOf("ADMIN-RETRO")).toBeLessThan(text.indexOf("WORKER-RETRO"));

  await page.getByLabel("Search tickets").fill("hides where docs");
  await expect(workerEntry).toBeVisible();
  await expect(admin).toHaveCount(0);
  await page.getByLabel("Search tickets").fill("");

  await admin.getByRole("button", { name: `Open ticket ${old.id}`, exact: true }).click();
  await expect(page.getByRole("dialog", { name: `#${old.id} ${old.title}`, exact: true })).toBeVisible();
});

// A project whose design stage has one command check, run in the worker's workspace.
async function applyTraceProject(harness: Harness, project: string, repository: string, stages: unknown[]) {
  const config = (await harness.api("/api/v1/projects/board-e2e")).body;
  config.metadata.project = project;
  config.spec.repository = repository;
  config.spec.agents = [{ name: "developer", provider: { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } }, prompt: "Developer standing instructions." }];
  config.spec.workflows = { feature: { stages } };
  const configFile = path.posix.join(harness.root, `${project}-workflow.json`);
  await harness.writeFile(configFile, JSON.stringify(config));
  await harness.command("apply", "-f", configFile);
}

async function openTicketTrace(page: import("@playwright/test").Page, harness: Harness, ticket: { id: number; title: string }) {
  await page.goto(harness.url);
  await page.getByRole("button", { name: "Agency UI", exact: true }).click();
  await page.getByRole("button", { name: `Open ticket ${ticket.id}: ${ticket.title}`, exact: true }).click();
  const details = page.getByRole("dialog", { name: `#${ticket.id} ${ticket.title}`, exact: true });
  await details.getByRole("button", { name: "Trace", exact: true }).click();
  return details;
}

test("shows a ticket's trace with nesting, a failed check linked to its output and a running check that finishes", async ({ page, harness }) => {
  await applyTraceProject(harness, "trace-e2e", "github.com/acme/trace-e2e", [
    { name: "design", agent: "developer", prompt: "Design it.", verification: { execution: "worker-workspace", checks: [{
      name: "tests", kind: "command", command: { run: "echo checking; while [ -f check-hold ]; do sleep 0.2; done; test -f check-pass || { echo missing check-pass >&2; exit 1; }", timeout: "2m" } }] } },
    { name: "implement", agent: "developer", prompt: "Implement it." },
  ]);
  const ticket = JSON.parse((await harness.command("ticket", "create", "--project", "trace-e2e", "--workflow", "feature", "--title", "Traced ticket", "-o", "json")).stdout);
  const receipt = JSON.parse((await harness.command("ticket", "dispatch", String(ticket.id), "-o", "json")).stdout);
  // Leaving design runs the check, which fails without check-pass.
  await harness.command("ticket", "transition", String(ticket.id), "-o", "json").then(() => { throw new Error("the check should fail"); }, () => {});

  const details = await openTicketTrace(page, harness, ticket);
  // Nesting: dispatch's children appear only after expanding it.
  const dispatchRequest = details.getByRole("button", { name: /^POST \/api\/v1\/tickets\/\{id\}\/dispatch · /, });
  await expect(dispatchRequest).toBeVisible();
  await expect(details.getByRole("button", { name: /^paseo\.workspace\.create/ })).toHaveCount(0);
  await details.getByRole("button", { name: "Expand POST /api/v1/tickets/{id}/dispatch", exact: true }).click();
  await details.getByRole("button", { name: "Expand dispatch", exact: true }).click();
  await expect(details.getByRole("button", { name: /^paseo\.workspace\.create/ })).toBeVisible();
  await expect(details.getByRole("button", { name: /^paseo\.agent\.create/ })).toBeVisible();

  // The failing transition is expanded down to the failed check, with its message.
  const failedCheck = details.getByRole("button", { name: /^transition\.check · check=tests exit=1 status=failed.*, error, \d+(\.\d)?(µs|ms|s)$/ });
  await expect(failedCheck).toBeVisible();
  await expect(details.getByText('check "tests" failed: exit code 1').first()).toBeVisible();

  // Span details and the link to the check's output.
  await failedCheck.click();
  const spanDetails = details.getByLabel("Span details");
  await expect(spanDetails.getByText("process.exit.code", { exact: true })).toBeVisible();
  await expect(spanDetails.getByText("agency.check.index", { exact: true })).toBeVisible();
  await spanDetails.getByRole("button", { name: "Show output", exact: true }).click();
  await expect(details.getByRole("button", { name: "Check tests: failed", exact: true })).toBeVisible();
  await expect(details.getByText(/^checking\s+missing check-pass$/)).toBeVisible();

  // Errors only keeps the failed transition's path and drops the dispatch.
  await details.getByRole("button", { name: "Errors only" }).click();
  await expect(dispatchRequest).toHaveCount(0);
  await expect(failedCheck).toBeVisible();
  await details.getByRole("button", { name: "Errors only" }).click();
  await expect(dispatchRequest).toBeVisible();

  // A running check shows as running and finishes without reopening the ticket.
  await harness.exec("sh", "-c", `cd "$0" && touch check-hold check-pass`, receipt.workspace.directory);
  const finishing = harness.command("ticket", "transition", String(ticket.id), "-o", "json");
  const running = details.getByRole("button", { name: /^transition\.check · check=tests.*, running for \d/ });
  await expect(running).toBeVisible({ timeout: 30_000 });
  await harness.exec("rm", "-f", path.posix.join(receipt.workspace.directory, "check-hold"));
  await expect(details.getByRole("button", { name: /^transition\.check · check=tests exit=0 status=passed.*, ok, / })).toBeVisible({ timeout: 30_000 });
  await expect(running).toHaveCount(0);
  await finishing;
});

test("opens a dispatched ticket's trace as its stages and agent turns, with no routine pull request polls", async ({ page, harness }) => {
  await applyTraceProject(harness, "pr-trace-e2e", "github.com/acme/trace-pr", [
    { name: "implement", agent: "developer", prompt: "Implement it." },
    { name: "pull-request", agent: "developer", prompt: "Open the pull request.", pullRequest: { maxRounds: 3 } },
    { name: "testing", agent: "developer", prompt: "Inspect the merged change." },
  ]);
  const ticket = JSON.parse((await harness.command("ticket", "create", "--project", "pr-trace-e2e", "--workflow", "feature", "--title", "Watched pull request", "-o", "json")).stdout);
  const receipt = JSON.parse((await harness.command("ticket", "dispatch", String(ticket.id), "-o", "json")).stdout);
  const dir = receipt.workspace.directory, origin = path.posix.join(harness.root, "origin.git");
  await harness.exec("git", "init", "-q", "--bare", origin);
  await harness.exec("git", "-C", dir, "remote", "add", "origin", origin);
  await harness.publishGitHub("acme", "trace-pr", { pullRequests: {} });
  const developer = harness.agentToken(ticket.id, "pr-trace-e2e", "developer", receipt.dispatch_id);
  await asAgent(harness, developer, "ticket", "transition", String(ticket.id), "-o", "json");

  const git = (...args: string[]) => harness.exec("git", "-C", dir, "-c", "user.name=Agency-Test", "-c", "user.email=agency-test@example.invalid", ...args);
  const branch = (await git("rev-parse", "--abbrev-ref", "HEAD")).stdout.trim();
  await harness.exec("sh", "-c", `cd "$0" && echo first > feature.txt`, dir);
  await git("add", "-A"); await git("commit", "-qm", "feature");
  await git("push", "-q", "origin", `HEAD:refs/heads/${branch}`);
  const head = (await git("rev-parse", "HEAD")).stdout.trim();
  await harness.publishGitHub("acme", "trace-pr", { pullRequests: { "7": pullRequestNode("acme/trace-pr", 7, branch, head) } });
  // Opening the watch is reported as a refused transition: the ticket now waits for the pull request.
  await asAgentRefused(harness, developer, "ticket", "transition", String(ticket.id), "-o", "json");
  await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.pull_request?.number === 7, 60_000);
  // Let the watch poll a few times: the trace must record none of them.
  await poll(() => harness.api(`/api/v1/tickets/${ticket.id}`), r => r.body.pull_request?.observed_at !== undefined, 60_000);
  await new Promise(resolve => setTimeout(resolve, 3_000));
  const trace = (await harness.api(`/api/v1/tickets/${ticket.id}/trace?limit=5000`)).body;
  expect(trace.spans.filter((sp: any) => sp.name === "pull_request.poll")).toHaveLength(0);

  const details = await openTicketTrace(page, harness, ticket);
  // The ticket, its stages and the agent's turn show without a click: the ticket and its stages open by themselves.
  await expect(details.getByRole("button", { name: /^ticket · Watched pull request, running for / })).toBeVisible();
  await expect(details.getByRole("button", { name: /^ticket\.stage · stage=backlog end=dispatched to=implement, ok, / })).toBeVisible();
  await expect(details.getByRole("button", { name: /^ticket\.stage · stage=implement end=transition to=pull-request, ok, / })).toBeVisible();
  await expect(details.getByRole("button", { name: /^ticket\.stage · stage=pull-request, running for / })).toBeVisible();
  // The agent yielded to the pull request's human review: its turn ended and the ticket waits.
  const turn = details.getByRole("button", { name: /^agent\.turn · agent=developer start=stage end=waiting_for_pull_request, ok, / });
  await expect(turn.first()).toBeVisible();
  await expect(details.getByRole("button", { name: /^ticket\.wait · waiting_for=pull_request pr=7, running for / })).toBeVisible();
  // Operations stay below their turns until opened; the routine polls are not rows at all.
  await expect(details.getByRole("button", { name: /^pull_request\.poll/ })).toHaveCount(0);
  await expect(details.getByText(/pull_request\.poll ×\d+/)).toHaveCount(0);

  // A turn's details list its attributes and its events, and the PR links stay available from the request spans.
  await turn.first().click();
  const spanDetails = details.getByLabel("Span details");
  await expect(spanDetails.getByText("agency.turn.start_reason", { exact: true })).toBeVisible();
  await expect(spanDetails.getByText("agency.agent.name", { exact: true })).toBeVisible();
  await expect(spanDetails.getByText("agency.paseo.agent.id", { exact: true })).toBeVisible();
});

/** The fake gh's node for an open, mergeable pull request with one passing check. */
function pullRequestNode(repo: string, number: number, branch: string, head: string) {
  const page = { hasNextPage: false, endCursor: "" };
  return {
    id: `PR_${number}`, number, url: `https://github.com/${repo}/pull/${number}`, state: "OPEN", merged: false, mergedAt: null, isDraft: false,
    author: { __typename: "User", login: "agency-bot" }, mergedBy: null, mergeCommit: null, headRefName: branch, headRefOid: head, baseRefName: "main", isCrossRepository: false,
    baseRef: { target: { oid: "b".repeat(40) }, compare: { status: "AHEAD", aheadBy: 1, behindBy: 0, headTarget: { oid: head } } },
    mergeable: "MERGEABLE", mergeStateStatus: "CLEAN", reviewDecision: null, reviewRequests: { nodes: [] },
    commits: { nodes: [{ commit: { oid: head, statusCheckRollup: { contexts: { pageInfo: page, nodes: [{
      __typename: "CheckRun", name: "unit", status: "COMPLETED", conclusion: "SUCCESS", detailsUrl: `https://github.com/${repo}/actions/runs/${100 + number}`, checkSuite: { workflowRun: { databaseId: 100 + number } } }] } } } }] },
    reviewThreads: { pageInfo: page, nodes: [] }, comments: { pageInfo: page, nodes: [] }, reviews: { pageInfo: page, nodes: [] },
  };
}
