---
title: QA videos
weight: 3
---

When an agent changes something a person can see (the Agency UI, a web app in the project, a CLI flow), reading the diff is the slow way to judge it. A **QA video** is a short recording of the changed flow that the agent attaches to the ticket, with the steps to repeat it by hand. The admin watches it inline in the Agency UI before accepting the stage.

![The verification steps: attachment checks first, then command checks, agent review and human gates.](/diagrams/verification.svg)

The pieces are ordinary Agency features: [attachments](/guides/workflows.md#attach-evidence) store the files, a stage with its own prompt asks for them, an `attachment` check can require them, and a [human gate](/guides/workflows.md#human-acceptance) lets the admin accept the stage after watching.

## Record a flow

Record with Playwright's `recordVideo`, driven by a short Node script that the agent writes next to its work (outside the repository, or ignored by Git). One flow per video, at most about 60 seconds, 1280×720 (960×540 for a smaller file):

1. **Pick a free port.** Listen on port `0` with `net.createServer()`, read the port, close the server, then start the app with that port (`PORT=…`, `--port …`, whatever the project uses). Another process could take the port in between; the script fails clearly if the app does not come up.
2. **Wait for the app.** Poll its URL until it answers, with a timeout. Start it in its own process group and kill the group at the end, also on failure.
3. **Record.** `chromium.launch()`, then `browser.newContext({ viewport: { width: 1280, height: 720 }, recordVideo: { dir, size: { width: 1280, height: 720 } } })`. Drive only the changed flow: show the starting state, each step and the result, and for a fix the previously broken behavior working. Wait for visible results instead of sleeping, but pause about a second on the states a reviewer must see.
4. **Save.** `await context.close()`, then `await page.video().saveAs("qa-flow.webm")`.
5. **Write the steps** in `qa-flow.md` and **attach both**:

```sh
agency ticket attachment upload 51 qa-flow.webm
agency ticket attachment upload 51 qa-flow.md
```

Agent containers have Playwright's Chromium cache mounted (`/home/sandbox/.cache/ms-playwright`). Use the project's own Playwright when it has one. Otherwise install a Playwright whose Chromium matches the cache (Playwright 1.64 goes with Chromium 1248) into a scratch directory outside the repository, or run `npx playwright install chromium`.

A UI flow is mostly still frames, so webm (VP8) compresses it well. Measured with Playwright: 20 s at 1280×720 is 1.2 MB, 60 s at 1280×720 is 3.6 MB and 60 s at 960×540 is 3.2 MB. The upload limit is 10 MiB for every file. If a recording is larger, record a shorter flow or a smaller viewport.

### The how-to-test steps

Put the steps in a **Markdown attachment with the same base name** as the video (`qa-flow.md` next to `qa-flow.webm`, uploaded in the same stage). The viewer shows it under the player, headed "How to test". List what to look at, the steps shown in the video and how to repeat them by hand (URL, commands, test data). The Markdown file also stays in the ticket's file list as an attachment of its own.

### This repository's own UI

The flow under test in this repository is the Agency UI in Paseo, and the [UI browser tests](/contributing/ui-browser-tests.md) already start a disposable Agency and Paseo. Recording reuses them:

```sh
mise run ui:qa:record -- e2e/qa/attachment-video.qa.ts
```

A script in `plugins/paseo-agency-ui/e2e/qa/NAME.qa.ts` uses the same `harness` fixture as the browser tests (seed tickets through the API, act as agents, drive the UI); the browser tests never run these files. The task prints the path of each recorded `video.webm`; `qa-results/` is ignored by Git. `attachment-video.qa.ts` is the committed example: it records a flow, uploads it with a companion Markdown file, and plays it in the viewer.

### CLI flows

A CLI flow has no page to record. Attach a Markdown transcript of the commands and their output instead. A project whose QA is CLI-only sets the attachment check's `types` to `[text/markdown]`. A terminal recording in webm or mp4 from another tool works like any other video.

## Watch it in the Agency UI

Open the ticket: a video appears in the **Files** list of the stage it was recorded in, with a video icon. **Preview NAME.webm** opens the viewer, which shows "Loading video NN%" while it reads the file, then a player with play, pause and a timeline you can seek. The how-to-test steps are under the player, and the arrow keys move between attachments unless the player has focus (then they seek).

- The bytes travel through the Agency UI plugin's server, which holds the admin token, in 1 MiB ranges. The browser joins them into one `Blob` and plays it from a `blob:` URL, so seeking needs nothing more from the server. A video is never copied into a base64 string.
- **Web, desktop app and mobile web** play it. WebM plays in Chromium-based browsers and Firefox; Safari's support is recent, so some iPhone browsers cannot play it. When the browser can't, the viewer says so and keeps the download action. MP4 plays only where the browser has the H.264 codec.
- **The native phone app** has no video player available to plugins, so the row says "Play this video in the Paseo desktop app or a browser."
- WebM files written by a browser's `MediaRecorder` may lack a duration; some browsers then don't know the total length until they have played to the end. The player seeks to the end and back once to find it. Playwright's recordings always carry their duration.

## Server behavior

- Agency accepts `video/webm` and `video/mp4` after checking that the content matches the type (a WebM starts with the EBML signature `1A 45 DF A3`, an MP4 has `ftyp` at byte 4). A mismatch is refused with `400`. Other types, including other `video/*` types, are stored like any file and are download-only.
- Videos keep the 10 MiB upload limit; the `413` message advises a shorter flow or smaller viewport. A minute of a UI flow is a few MB, and a larger blob would hold Agency's single database connection longer.
- Stored webm and mp4 files are served with `Content-Disposition: inline` and a content security policy that allows media from the same origin and nothing else. Every other attachment keeps `Content-Disposition: attachment` and the sandbox policy.
- `GET /api/v1/tickets/{id}/attachments/{attachment}` answers a single `Range` request with `206 Partial Content` for every attachment, so API clients can seek or resume (`curl -r 0-1023`). See the [HTTP API](/reference/api.md).

## Ask for a QA video in a workflow

A QA step is an ordinary stage with its own prompt, between implement and the human decision. The stage's agent records the flow, attaches the video and its steps, and transitions. It can be the implementing agent (it knows the change and keeps its session) or a separate tester for an independent look.

A prompt alone relies on the agent remembering. Add an `attachment` check to make Agency enforce it:

```yaml
verification:
  checks:
    - name: qa-video
      kind: attachment
      attachment:
        types: [video/webm, video/mp4]
  gates:
    - name: human
```

The check passes when the ticket has an attachment of one of the `types` that was uploaded **in the stage being left**. A video from an earlier stage doesn't count; who uploaded it doesn't matter. Attachment checks need no worker workspace, run before the command checks (so a missing video fails at once), and always run, even when command checks are skipped after a review. If the video is missing the transition fails with `no attachment of type video/webm or video/mp4 was uploaded in stage qa; attach one with agency ticket attachment upload 51 FILE`. The worker's stage instructions list the requirement, and the ticket's checks list shows the attachments that matched.

The complete [QA workflow example](/examples/agency-workflow-qa.yaml) has an `implement` stage with command checks, a `qa` stage with the prompt and check above and a human gate, then a `pull-request` stage. Fixes made in the `qa` stage aren't covered by the `implement` stage's command checks; add the same command checks to `qa` if you expect fixes there.

The [Project YAML reference](/reference/project-yaml.md#attachment-checks) lists the check's fields.
