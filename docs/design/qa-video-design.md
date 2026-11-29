# QA video design

Status: design (ticket 51). This document describes how an agent records a short
video of the flow it changed, attaches it to the ticket with how-to-test steps,
and how the admin watches it inline in the Agency UI before approving. It also
covers how a workflow asks for that video and can require it.

The idea comes from paseo-multitrack's QA step (`docs/tracks.md`, "QA"). That
repository is GPL-3.0. Agency (Apache-2.0) takes ideas from it but no code or
prompt text. Everything below, including the prototype, was written for Agency.

## Problem

When an agent changes something a person can see (the Agency UI, a web app in
the project being worked on, a CLI flow), the admin approves it from a diff, a
checks list and, at best, screenshots. A short video of the changed flow shows
more and is quicker to judge. Agency can't take one today:

- `agency ticket attachment upload ID FILE` stores any file up to 10 MiB in
  SQLite (`ticket_attachments.data`, `maxAttachmentSize` in
  `internal/server/attachments.go`), so a webm can be attached. But the UI only
  offers it as a download.
- `GET /api/v1/tickets/{id}/attachments/{attachment}` always answers
  `Content-Disposition: attachment`, `Content-Security-Policy: default-src 'none'; sandbox`
  and `X-Content-Type-Options: nosniff`, without HTTP Range support.
- The UI plugin previews raster images and Markdown only
  (`plugins/paseo-agency-ui/client/attachments.tsx`). Its server reads a whole
  attachment in one RPC (`attachment.read`, `server/attachments.ts`) and the client
  shows it as a base64 `data:` URI.
- No workflow stage asks for a recording, and nothing checks that one was made:
  attachments are "informational evidence" (`docs/content/concepts.md`).

## Goals and boundaries

- An agent in an isodev worktree records a short webm of a UI flow with one
  documented recipe and attaches it, with how-to-test steps, with
  `agency ticket attachment upload`.
- The Agency UI plays video attachments inline, with play, pause and seek, in
  the Paseo web and desktop app. The phone app says where to play it instead.
- The server accepts `video/webm` and `video/mp4`. It checks that their content
  matches the declared type and serves them so that a browser can play them,
  with Range requests. Every other attachment keeps today's download headers.
- A workflow can have a QA stage whose prompt asks for the video. The stage can
  require one with a server-side check, so the agent learns before the human
  gate that it forgot.
- Documentation: a page on QA videos, the Project YAML reference and an example
  project.

Out of scope (from the ticket): audio, screenshot-only flows (images already
preview), transcoding, storage outside SQLite, and changing the awf project's
own workflow.

## Prototype

The playback approach below was prototyped before this design was written. The
prototype ran in the real Paseo web app (daemon and web client 0.18.1) of the UI
e2e stack (`integration/compose.yaml` and `compose.ui.yaml`), driven by Playwright's
Chromium from the isodev container. It:

1. recorded a 20-second flow of the Agency UI (open the board, open and close a
   ticket) at 1280×720 with Playwright's `recordVideo`, into a 1.2 MB webm;
2. uploaded the video and a companion Markdown file through the Agency API;
3. opened the ticket in the Agency UI and clicked **Preview qa-flow.webm**. The
   viewer read the file in 1 MiB chunks through a new plugin RPC, built a
   `blob:` URL and rendered a DOM `<video controls playsInline>`;
4. asserted `src` starts with `blob:`, `duration` is 20.64 s, `currentTime`
   advances after `play()` and a seek to `duration / 2` lands there. A click on
   the player's own timeline at 80% of its width moved playback from 12.9 s to
   17.4 s;
5. narrowed the window to 390×844 (mobile web). The video scaled down inside the
   viewer.

![The prototype playing a recorded QA video in the Agency UI's attachment viewer, with the native controls showing](qa-video-prototype.png)

Ticket 51 has the prototype's evidence as attachments from the design stage:
`qa-video-prototype-desktop.png` (above), `qa-video-prototype-mobile-web.png`,
`qa-video-prototype-session.webm` (a recording of the whole prototype session:
the viewer playing, then seeking) and `qa-video-prototype.patch` (the throwaway
code: about 40 lines in the client, an RPC and a spec). The prototype was not
committed. It loaded chunks by fetching the whole attachment and slicing it in the
plugin server; the design replaces that with HTTP Range requests.

The prototype measured recording sizes for the same kind of UI flow:

| Recording | Size |
| --- | --- |
| 20 s, 1280×720 | 1.2 MB |
| 60 s, 1280×720 | 3.6 MB |
| 60 s, 960×540 | 3.2 MB |

A UI flow is mostly still frames, so VP8 compresses it well. Sixty seconds at
1280×720 uses about a third of today's 10 MiB limit.

### Duration of a webm

Some webm files have no duration in their header, typically those written by
the browser's `MediaRecorder`. For such a file, some browsers report
`duration === Infinity` until playback has been seeked to the end, and the
timeline has no known total length. The prototype spec carried a guard
for this (if `duration` isn't finite, seek to `1e9`, wait for `seeked`, seek back
to 0) before it read `duration`, so its 20.64 s alone doesn't show whether the
guard was needed. A separate measurement, in the same Chromium (Playwright 1.64)
from a `blob:` URL, read `duration` at `loadedmetadata`, before any seek:

| File | `duration` at `loadedmetadata` | after seeking to the end |
| --- | --- | --- |
| Playwright `recordVideo`, 20 s (`qa-video-sample.webm`) | 20.64 | 20.64 |
| Playwright `recordVideo`, the prototype session (`qa-video-prototype-session.webm`) | 12.4 | 12.4 |
| Canvas `MediaRecorder`, 2 s, no duration element | 1.949 | 1.949 |

Playwright's recordings carry their duration, so the admin's timeline shows the
total length from the start, and the timeline click above (12.9 s to 17.4 s)
describes the default experience. Chromium also worked out the
`MediaRecorder` file's duration from the complete blob. Other browsers and older
Chromium builds (an older Electron in the desktop app, Firefox, Safari) may still
report `Infinity` for such files, and the design must not depend on the browser.
How the player and the tests handle it is under [Duration guard](#duration-guard)
below.

## Playback in the plugin

### Chosen approach: chunked RPC, `blob:` URL, DOM `<video>`

The client can't fetch the Agency server itself: the admin token lives in the
plugin's server settings, and the browser may not reach the Agency URL at all. So
the bytes travel through the plugin server, as they do for images today. The
difference is that they travel in chunks:

- New RPC `attachment.read-range` (`shared/board.ts`): input `serverUrl`,
  `ticketId`, `attachmentId`, `offset` (≥ 0) and `length` (1 to 1 MiB); output
  `{ data }`, base64 of at most 1 MiB, so at most 1,398,104 characters. The plugin
  server (`server/attachments.ts`, `readRange`) requests
  `Range: bytes=offset-(offset+length-1)` from Agency through the generated client.
  It checks that the 206 body has the expected length (`min(length, size - offset)`).
  If an older Agency without Range support answers 200 with the whole file, the
  plugin server slices it, so the new plugin keeps working against an old server.
- The client component `VideoPlayer` (`client/attachments.tsx`) reads chunks
  in order from offset 0 to `attachment.size` (known from the list), shows
  "Loading video NN%", then joins them into one `Blob` of the attachment's type.
  It passes `URL.createObjectURL(blob)` to
  `createElement("video", { src, controls: true, playsInline: true, preload: "metadata", "aria-label": "Video FILENAME" })`.
  Lowercase `createElement` from React renders a DOM element through react-native-web's
  react-dom, which is the only way to get `<video>`: Paseo gives plugin clients
  only `react`, `react-native`, `@tanstack/react-query`, `zod` and its own SDK
  (`external` in the 0.18.1 plugin compiler). There is no video component among them.
- The object URL is revoked when the player unmounts, or when the viewer moves to
  another attachment. The bytes are not kept in the react-query cache: one open
  video holds at most about 10 MiB, as a `Blob`, never as a string.
- No autoplay. Playwright recordings have no audio track.
- <a id="duration-guard"></a>**Duration guard.** On `loadedmetadata`, if
  `duration` is not finite, the player sets `currentTime` to a large offset
  (`1e9`), waits for `seeked` (with a 5-second timeout), then sets it back to 0,
  and only then shows the element (it stays hidden behind the loading indicator
  until then). The browser then knows the length, and the timeline is usable
  before the first play. For Playwright recordings, and in current Chromium,
  `duration` is already finite and the guard does nothing. If the guard times
  out, the player is shown anyway: it still plays, but the timeline may not show
  the total until playback reaches the end.
- When the element fires `error` (a codec the browser lacks, for example H.264 in
  a Chromium without proprietary codecs, or a corrupt file), the player is replaced
  by "This browser can't play this video." and the download action.
- Download of a video uses the loaded `Blob` (an `<a download>` with the
  object URL) instead of `attachment.read`, so it isn't one 14 MB base64 message.

Why 1 MiB chunks: each response is a 1.4 MB message. That stays under every Paseo
limit found in 0.18.1: 100 MiB per WebSocket message, 32 MiB through the relay and
about 5.3 MB per host-channel frame (`MAX_HOST_CHANNEL_FRAME_BYTES` in the web
client). A 10 MiB video is 10 sequential requests. Parallel requests would save
little on a local daemon and would make progress and cancellation harder to read.

Seeking needs nothing more. The whole file is in a `Blob`, so the browser seeks
inside it. The prototype seeked both by setting `currentTime` and by clicking
the timeline.

### Where the player appears

- **Files list.** A `video/webm` or `video/mp4` attachment gets its own row with a
  `Video` icon, under the stage it was recorded in. The row's button is
  "Preview FILENAME", as for Markdown files, and it opens the full-window viewer.
  The board does not show inline thumbnails for videos: each thumbnail would
  have to load the whole file.
- **Viewer.** For a video, the viewer body is the player, fitted to the window
  (`maxWidth` and `maxHeight` 100%). Videos count as previewable, so
  previous/next and "N of M" include them.
- **How-to-test steps beside the video.** When the same stage has a Markdown
  attachment with the same base name (`qa-flow.webm` and `qa-flow.md`), the viewer
  shows it under the player, headed "How to test", in a scroll view. The
  player takes up to 60% of the height. The Markdown file stays in the list as its
  own attachment too.
- **Keys.** Escape still closes the viewer. ArrowLeft/ArrowRight move between
  attachments unless the focused element is the `<video>`
  (`document.activeElement?.tagName === "VIDEO"`). Then the overlay handler
  doesn't consume the key and the player's own seek-by-keyboard works.

### Mobile

- **Mobile web** (a phone browser on the Paseo web app) is still `Platform.OS === "web"`
  with a DOM, so the player works. The prototype checked the narrow layout at
  390×844. WebM plays in Chromium-based browsers and Firefox. Safari's WebM
  support is recent and not universal, so not every iPhone browser will play it.
  When it can't, the player's `error` handler shows the "can't play" message.
  This wasn't tested on a real phone.
- **The native Paseo phone app** (`Platform.OS` `ios` or `android`) has no DOM and
  no video module available to plugins. There, the row shows the video's name, size
  and stage. The viewer, and the row's subtitle, say "Play this video in the Paseo
  desktop app or a browser." The phone app already can't download attachments:
  "Open the board in a browser to download files."

### Alternatives considered

- **`data:` URI, like images.** A 10 MiB video becomes a 14 MB string, copied
  again into the element. Some browsers limit media `data:` URIs, and seeking a
  `data:` source is not reliable everywhere. Rejected.
- **One `attachment.read` call, then a Blob.** That is the current image path. The
  single message can reach 14 MB, which is above the host-channel frame limit, and
  nothing can be shown while it loads. Rejected for video. Images keep it for now
  (see Known gaps).
- **`<video src>` pointing at the Agency API.** The browser can't send the
  bearer token and may not reach Agency at all. Rejected.
- **A streaming source (MediaSource Extensions) fed by chunks.** Playback could
  start before the last chunk arrives. But MSE needs codec strings and, for
  WebM, init/cluster parsing. Playwright's webm isn't segmented for MSE, and the
  file is at most 10 MiB anyway. Rejected as unneeded.

## Server: types, limits and headers

### Accepted video types

`video/webm` and `video/mp4` are the playable types. Agency treats an upload as a
video when its declared media type (parameters ignored) is one of them. For those,
the upload is checked against the file's signature:

- `video/webm`: the file starts with the EBML magic `1A 45 DF A3`.
- `video/mp4`: bytes 4–7 are `ftyp`.

A mismatch is `400 invalid attachment: content is not a WebM video` (or MP4). The
check keeps a mislabelled file out of the inline path below. Other `video/*` types
(for example `video/quicktime`) are still accepted, like any other file, as
download-only attachments with today's headers.

WebM (VP8/VP9) is the recommended format: Playwright records it, and every
Chromium build plays it, including the desktop app's Electron and Playwright's own
Chromium. MP4 is accepted for recordings made with other tools. Whether H.264 plays
depends on the browser (Chrome, Edge, Safari and Electron do; Playwright's
Chromium doesn't).

### Size limit: keep 10 MiB for everything

Video keeps the general 10 MiB limit. The evidence:

- 60 seconds of a UI flow at 1280×720 is 3.6 MB with Playwright's encoder (table
  above). The recommended recording (at most 60 s, at most 1280×720) fits with
  room to spare.
- Raising it only for video would make SQLite rows bigger. Agency's database has
  one connection (`db.SetMaxOpenConns(1)` in `internal/tickets/store.go`), so a
  larger blob read or write holds every other request for longer. It would also
  grow the WAL and backups and need a separate plugin limit, for little gain:
  a QA video longer than a minute is a worse QA video.

The 413 message for a video says what to do: `attachment exceeds size limit (10 MiB); record a shorter flow or a smaller viewport`.
The CLI's local check gives the same advice for `.webm` and `.mp4` files.

### SQLite storage stays

Attachments already go up to 10 MiB, and this design adds no larger size. A QA
stage adds about 1–4 MB per ticket. Deleting a ticket deletes its
attachments, as today (`DeleteTicket` in `internal/tickets/store.go`). There are no new
tables or columns. Range reads (below) use
`SELECT substr(data, ?, ?)`. SQLite still materialises the whole blob in its own
memory for `substr`, but Go allocates only the requested range. At 10 MiB
that is a few milliseconds per chunk on the single connection. If videos ever
need more than 10 MiB, a design that uses blob storage outside SQLite should come
first (out of scope).

### Range requests

`GET /api/v1/tickets/{id}/attachments/{attachment}` supports a single byte range,
for every attachment type:

- Every 200 and 206 answer has `Accept-Ranges: bytes` and a strong
  `ETag: "ATTACHMENT_ID"`. Attachments are immutable, and their IDs are
  `AUTOINCREMENT`, never reused.
- `Range: bytes=a-b`, `bytes=a-` or `bytes=-n` is answered with
  `206 Partial Content`, `Content-Range: bytes a-b/size` and those bytes.
  `b` past the end is clamped to `size - 1`.
- An unsatisfiable range (`a >= size`, including any range on an empty file) is
  `416` with `Content-Range: bytes */size`.
- Several ranges, an unknown unit or invalid syntax are ignored: the answer is the
  whole file with 200. RFC 9110 lets a server ignore Range. Multipart responses
  aren't worth the code for our clients.
- `If-Range` that doesn't equal the ETag turns the request into a plain 200.

The handler resolves the range from the attachment's metadata (`size`), then
reads only those bytes (`Store.AttachmentRange`). If the attachment is deleted
between the two queries, the request gets 404, as any read of a deleted
attachment does.

Is Range still needed when the UI plays from a `blob:` URL? Not for seeking. It
is what lets the plugin server read a chunk without loading the whole attachment
for every chunk: the prototype loaded 10 MiB per 1 MiB chunk. It also lets API
clients resume downloads and stream: `curl -r`, or a player such as mpv given the
`Authorization` header, can seek without downloading everything. The ticket's
acceptance criteria also ask for it. The CLI's `download` keeps downloading the
whole file.

### Response headers

Every attachment except videos keeps exactly today's headers:
`Content-Disposition: attachment; filename=…`,
`Content-Security-Policy: default-src 'none'; sandbox` and
`X-Content-Type-Options: nosniff`.

A stored `video/webm` or `video/mp4` attachment (which passed the signature check
on upload) is served with:

- `Content-Disposition: inline; filename=…`
- `Content-Security-Policy: default-src 'none'; media-src 'self'; sandbox allow-same-origin`
- `X-Content-Type-Options: nosniff`

The UI doesn't need these headers, because it plays from a `blob:` URL. They are
for a browser that opens the API URL itself (through a proxy that adds the token,
for example). Evidence from Chromium (Playwright 1.64), loading a webm directly
with each header set:

| CSP | Result |
| --- | --- |
| `default-src 'none'; sandbox` (today) | blocked: media load violates `default-src 'none'` |
| `default-src 'none'; media-src 'self'; sandbox` | blocked: the sandboxed document's opaque origin fails CORS for its own video |
| `default-src 'none'; media-src 'self'` | plays |
| `default-src 'none'; media-src 'self'; sandbox allow-same-origin` | plays |

The last row is the safest that plays. The sandbox still forbids scripts,
forms, popups and plugins (no `allow-scripts`), and `allow-same-origin` without
scripts gives the document nothing to run. With `nosniff` and a video type, the
browser renders a media document, never HTML. So `inline` is safe only for the
two allow-listed, signature-checked types, and only they get it.

## Recording

### Generic recipe (any web app)

The supported way to record is Playwright's `recordVideo`, from a short Node
script the agent writes next to its work (outside the repository, or
gitignored). The QA page documents an Agency-authored reference script. Its
outline:

1. **Free port.** Listen on port 0 with `net.createServer()`, read the port, close
   the socket, then start the app with that port (`PORT=…`, `--port …`, whatever
   the project uses). A second process could take the port in between. That's
   acceptable for one agent in one container; the script fails clearly if the app
   doesn't come up.
2. **Wait for the app.** Poll its URL until it answers (or a ready line appears),
   with a timeout. Start it in its own process group and kill the group at the end,
   also on failure.
3. **Record.** `chromium.launch()`, then
   `browser.newContext({ viewport: { width: 1280, height: 720 }, recordVideo: { dir, size: { width: 1280, height: 720 } } })`.
   Drive only the changed flow. Wait for visible results rather than sleeping, but
   pause about a second on the states a reviewer must see.
4. **Save.** `await context.close()`, then `page.video().saveAs("qa-flow.webm")`.
5. **Attach.** Write `qa-flow.md` with the how-to-test steps (below), then
   `agency ticket attachment upload ID qa-flow.webm` and
   `agency ticket attachment upload ID qa-flow.md`.

Guidance in the docs and the example prompt: one flow per video, at most about
60 seconds, 1280×720 (960×540 for a smaller file). Show the starting state, each
step and the result; for a fix, show the previously broken behaviour working.

Playwright in isodev: agent containers have Playwright's browser cache mounted
(`/home/sandbox/.cache/ms-playwright`, Chromium 1248, which goes with Playwright
1.64.x). Use the project's own Playwright when it has one. Otherwise install
`playwright@1.64` into a scratch directory outside the repository, so the
cached Chromium matches. The QA page states the version pairing and how to run
`npx playwright install chromium` when it doesn't match.

### Agency's own UI: `mise run ui:qa:record`

For this repository, the flow under test is the Agency UI in Paseo, and the UI
e2e stack already starts a disposable Agency and Paseo on ports Docker allocates.
So recording reuses it:

- `plugins/paseo-agency-ui/playwright.qa.config.ts` extends the e2e config with
  `testMatch: "**/*.qa.ts"` (the e2e suite matches only `*.spec.ts`, so QA scripts
  never run in `ui:test:e2e`), `outputDir: "qa-results"`, and
  `use: { viewport: 1280×720, video: { mode: "on", size: 1280×720 } }`.
- QA scripts live in `plugins/paseo-agency-ui/e2e/qa/NAME.qa.ts` and use the
  same `harness` fixture as the e2e specs (`e2e/fixture.ts`): seed tickets
  through the API, act as agents, then drive the UI.
- `mise run ui:qa:record -- e2e/qa/NAME.qa.ts` (depends on `ui:test:e2e:deps`)
  runs Playwright with that config and prints the path of each recorded
  `video.webm`. `qa-results/` is gitignored.
- One QA script is committed as the example: `e2e/qa/attachment-video.qa.ts`
  records a short flow, uploads it with a companion Markdown file, then plays it
  in the viewer and seeks. Its recording is this ticket's proof in the implement
  stage.
- Agents may commit the QA script for their change next to it, or leave it
  uncommitted. The video is the evidence; the script is optional.

Free ports, startup and teardown are the harness's. Recording therefore runs
wherever `mise run ui:test:e2e` runs, including isodev with Docker.

### CLI flows

A CLI flow has no page to record. The QA page recommends a Markdown transcript
(the commands and their output) as the evidence, attached the same way. A
project whose QA is CLI-only sets the attachment check's `types` to
`[text/markdown]` (below). A video of a terminal from another tool
(webm or mp4) works like any other video. Agency doesn't ship a terminal
recorder.

### Where the how-to-test steps go

The steps go in a **companion Markdown attachment with the video's base name**
(`qa-flow.md` next to `qa-flow.webm`). The viewer shows it under the player. It
lists what to look at, the steps in the video, and how to repeat them by hand
(URL, commands, test data).

Alternatives:

- **A note on the attachment.** That means a new column (a schema migration), an
  API field, a CLI flag and UI editing, all for one use. A Markdown attachment
  already previews and needs none of these. Rejected.
- **The ticket description or a message.** The description belongs to the
  ticket's author, and edits would race the lead's. Messages go to the worker,
  not the admin. Neither sits next to the video. Rejected.

### CLI changes

`agency ticket attachment upload` guesses the type with
`mime.TypeByExtension`, which depends on the machine's `/etc/mime.types`: Go's
built-in table has no `.webm`, `.mp4` or `.md`. The CLI gets a small table
consulted first: `.webm` → `video/webm`, `.mp4` → `video/mp4`, `.md` →
`text/markdown`. No new flags. The 10 MiB message gains the advice for videos.

## Workflow integration

### A QA stage

QA is an ordinary stage with its own prompt, between implement and the human
decision (a human gate or the pull-request stage). The stage's agent records the
flow, attaches the video and its steps, and transitions. The admin watches the
video at the gate, inline, before accepting. The stage can use the implement
agent (it knows the change and keeps its session) or a separate `tester` agent
for an independent look. The example uses the developer.

### Requiring the evidence: an `attachment` check

A prompt alone relies on the agent remembering. The human gate would catch a
missing video, but only after a round trip through the admin. Agency's checks are
there to make such requirements deterministic, so the design adds a second check
kind, evaluated by the server:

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

Semantics:

- It passes when the ticket has at least one attachment whose stored type is in
  `types` and whose `stage` (recorded at upload) is the ticket's current stage.
  Workflows are linear (`stages` run in order, and Agency derives the route), so a
  ticket visits each stage once, and "uploaded in this stage" needs no time
  boundary. An attachment from an earlier stage doesn't count.
- The uploader doesn't matter: an admin's upload counts too.
- `types`: 1 to 8 media types, each `type/subtype` or `type/*`, compared without
  parameters and case-insensitively. Apply rejects invalid entries, an empty list,
  a missing `attachment` block on `kind: attachment`, and an `attachment` block on
  `kind: command` (and `command` on `kind: attachment`).
- Attachment checks need no workspace and no `execution`. A stage whose
  only checks are attachment checks (plus gates) is valid without
  `execution: worker-workspace`. They count 0 towards the 2-hour timeout budget.
- Order: within a transition attempt, attachment checks run first, in their
  listed order, before any command check, so a missing video fails in
  milliseconds without starting a terminal. The first failure stops the attempt,
  as for command checks. Attachment checks always run, even when command checks
  are skipped because they already passed on the commit a reviewer approved. They
  are cheap, and the evidence could have been deleted since.
- Result: a `CheckResult` with `kind: attachment`, `status` `passed` or `failed`,
  empty `command` and `working_directory`, and `stdout` listing the matching
  attachments (`#7 qa-flow.webm video/webm 1.2 MB`). On failure, `error` says what
  is missing and how to fix it: `no attachment of type video/webm or video/mp4 was uploaded in stage qa; attach one with agency ticket attachment upload 51 FILE`.
- Pull-request update rounds re-run only the previous stage's command checks
  (`c.Command != nil` in `pull_request_flow.go` already filters), so they never
  re-run attachment checks.
- What leaving the stage verifies, as shown to the worker (`ticketoutput`, the
  "Agency runs these checks" text), lists attachment checks as
  `- qa-video: an attachment of type video/webm or video/mp4 uploaded in this stage`.
  The UI's check rows show the same sentence where command checks show their
  command.

Stored state: no new tables or columns. The check definition is part of the
project configuration (JSON in `projects.config`). Its result is part of the
attempt's JSON in `transition_attempts.result`. Older attempts are unaffected. The
attachment rows it reads are immutable. Concurrency:

- An upload committed before the check's query is seen. One that commits after it
  isn't, and the agent transitions again. Agents upload before they transition, and
  uploads need the agent's active session.
- A deletion after the check passed doesn't undo the passed attempt. The result
  records which attachments it saw, by ID and name.
- A server restart during the attempt behaves as today: the attempt is recorded
  as failed ("request the transition again").

Alternative: **a command check calling `agency ticket attachment list`.**
Command checks run in a Paseo terminal that Agency creates with
`CreateTerminal(workspace, cwd, name)`, which takes no environment. `AGENCY_TOKEN`
is part of the agent's launch environment, not the terminal's, so the command
can't authenticate. Passing a token into
check terminals would widen what a check command can do. Rejected.

Alternative: **prompt and human gate only.** This still works: the check is
optional, and the QA page shows both. The check is recommended because it turns
"forgot the video" into an immediate, explained failure.

### Example Project YAML

`examples/agency-workflow-qa.yaml` (new):

```yaml
# The developer implements the change, then records a short video of the changed
# flow and attaches it with how-to-test steps. Agency requires the video before
# the admin is asked to accept the stage, and the admin watches it in the Agency
# UI. Then the developer opens the pull request.
#
# A fix made in the qa stage is not covered by the implement stage's checks.
# If you expect fixes there, add the same command checks to qa as well.
apiVersion: agency/v1
kind: Project
metadata:
  project: example-project
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
  agents:
    - name: developer
      provider:
        kind: codex
        codex:
          model: gpt-6.1
          thinking: medium
          mode: auto-review
      prompt: |
        Follow AGENTS.md. When Agency returns next_action: yield, end your turn.
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
          prompt: Implement the change and its tests, commit, then request a transition.
          verification:
            execution: worker-workspace
            checks:
              - name: unit-tests
                kind: command
                command:
                  run: npm test
        - name: qa
          agent: developer
          prompt: |
            Show the change working. Start the app on a free port and record the
            changed flow with Playwright's recordVideo at 1280x720, under a minute,
            one flow per video. Save it as qa-flow.webm and write qa-flow.md with
            what to look at and how to repeat the steps by hand. Attach both:
              agency ticket attachment upload TICKET qa-flow.webm
              agency ticket attachment upload TICKET qa-flow.md
            If the flow is broken, fix it, commit, and record again.
          verification:
            checks:
              - name: qa-video
                kind: attachment
                attachment:
                  types: [video/webm, video/mp4]
            gates:
              - name: human
        - name: pull-request
          agent: developer
          prompt: |
            Open the PR with gh. Describe what changed, why, and how it was
            tested, and mention the QA video on the ticket.
          pullRequest:
            maxRounds: 20
```

A fix made in the QA stage isn't covered by the implement stage's checks. A
project that expects fixes there adds its command checks to `qa` too. The
example's comment says so.

## Affected components

| Area | Change |
| --- | --- |
| `openapi/openapi.yaml` | `getAttachment`: optional `Range` and `If-Range` header parameters; `Accept-Ranges` and `ETag` headers on 200; a `206` response (binary, with `Content-Range`, `Accept-Ranges`, `ETag`, `Content-Disposition`, `Content-Security-Policy`, `X-Content-Type-Options`); a `416` response (`Content-Range`, `Error`). The 200's header descriptions mention the video variant. `Check`: optional `attachment` (`AttachmentCheck`: `types`, array of strings, 1–8). `CheckResult`: unchanged. |
| `internal/server/attachments.go` | Video signature check on upload; range parsing; 200/206/416 response types with the header sets above; video-specific 413 text. |
| `internal/tickets/attachments.go` | `AttachmentMeta` (no data) and `AttachmentRange(ctx, ticketID, id, offset, length)`; `StageAttachments(ctx, ticketID, stage)` (metadata only) for the check. |
| `internal/workflow/config.go` | `Check.Attachment *AttachmentCheck`; validation as above; `execution` and timeout budget only for command checks. |
| `internal/apimapping` | Map `attachment` both ways. |
| `internal/tickets/verification.go` | Run attachment checks first in `runVerification`; always run them, even when command checks are skipped; require a workspace only for command checks. |
| `internal/ticketoutput/verification.go` | Describe attachment checks in the stage verification text and in summaries. |
| `internal/cli/attachments.go` | Extension table; video advice in the size error. |
| `plugins/paseo-agency-ui/shared/board.ts` | `readAttachmentRange` RPC. |
| `plugins/paseo-agency-ui/server/attachments.ts`, `index.server.ts` | `readRange` through the generated client's `range` parameter, with the 200 fallback. |
| `plugins/paseo-agency-ui/shared/video.ts` | `normalizeDuration` (the duration guard). |
| `plugins/paseo-agency-ui/client/attachments.tsx` | Video rows, `VideoPlayer`, companion Markdown, key handling, native-app notice, blob download. |
| `plugins/paseo-agency-ui/client/ticket-details.tsx` | Attachment check rows. |
| `plugins/paseo-agency-ui/playwright.qa.config.ts`, `e2e/qa/attachment-video.qa.ts`, `.gitignore`, `mise.toml` | `ui:qa:record`. |
| `examples/agency-workflow-qa.yaml` | New example. |

Generated: `internal/api/api.gen.go`, the UI's generated client (`server/generated`)
and, if command help changes, `docs/content/reference/cli.md`, all through
`mise run generate`. No environment variables change. There is no database
migration.

## Documentation

- **New page: QA videos.** If ticket 49's Features section
  (`docs/content/features/`) has merged by the implement stage, the page goes
  there, following that section's structure. Otherwise it is
  `docs/content/guides/qa-evidence.md` (title "QA videos", weight after
  Pull requests). Contents: what a QA video is for; the recording recipe and
  reference script; the Agency repository's `mise run ui:qa:record`; length,
  resolution and size guidance; the companion Markdown convention; CLI flows;
  watching in the UI, including on mobile; the timeline of webm files without a
  duration (Playwright's always have one; `MediaRecorder` files may not, and the
  player's guard handles them); the QA stage, the `attachment` check
  and the example project.
- `docs/diagrams/verification.svg`: the steps become "1 · Attachment checks"
  (evidence uploaded in this stage, checked by the server, always run), then
  "2 · Command checks", "3 · Agent review", "4 · Human gates". The failure note
  next to step 1 says to attach the evidence and retry. The `desc` text is updated
  to match, and the SVG grows by one step. `docs/diagrams/workflow.svg` shows a
  stage list in general terms. It stays as it is, because a QA stage is just
  another stage; the QA page has the stage example.
- `docs/content/reference/project-yaml.md`: the `attachment` check kind, its
  fields and limits, and that `execution` is needed only for command checks.
- `docs/content/guides/workflows.md` "Attach evidence": playable video types,
  signature check, the 10 MiB advice. Replace "Evidence does not run checks or
  satisfy them by itself" with a pointer to attachment checks.
- `docs/content/guides/ui.md` "Ticket details": videos play in the viewer, with
  their how-to-test notes; the phone app's notice.
- `docs/content/reference/api.md`: Range support and the video headers.
- `docs/content/concepts.md`: the attachments paragraph mentions videos and
  attachment checks.
- `docs/content/guides/examples.md`: a row for the QA example.
- `docs/content/contributing/ui-browser-tests.md`: the video scenario in
  Coverage, and recording with `mise run ui:qa:record`.
- `AGENTS.md`: `mise run ui:qa:record` in the task list.
- `mise run docs:check` passes.

## Test plan

Go unit tests (`internal/server/attachments_test.go`, `internal/tickets/attachments_test.go`):

- Upload `video/webm` and `video/mp4` with valid signatures: 201, stored type
  kept. Mismatched content: 400 naming the type. `video/quicktime` and other
  types: accepted as today.
- Upload of 10 MiB + 1 byte as `video/webm`: 413 with the video advice; exactly
  10 MiB: 201.
- Download headers: a PNG, a Markdown file and an octet-stream file keep exactly
  today's `Content-Disposition: attachment`, sandbox CSP and `nosniff` (one table
  test that pins the values). A webm and an mp4 get `inline`, the media CSP and
  `nosniff`. All get `Accept-Ranges` and `ETag`.
- Range: `bytes=0-0`, `bytes=2-5`, `bytes=5-` and `bytes=-3` give 206 with
  the right `Content-Range` and body. An end past the size is clamped. `bytes=10-`
  on a 10-byte file and any range on an empty file give 416 with `bytes */size`.
  Multiple ranges, `items=0-1` and garbage give 200 with the whole body. A
  matching `If-Range` gives 206; any other gives 200.
- `AttachmentRange` reads only the range, and gives `ErrNotFound` for a deleted
  attachment. Auth on Range reads matches plain reads (an agent token of another
  ticket gets 404/403 as today). These cases go into the existing files:
  `internal/server/attachments_test.go` (an admin and another ticket's agent token
  reading a range), the lead attachment case in `internal/server/lead_auth_test.go`
  (a lead reads a range of its backlog ticket's attachment) and, for the new store
  read, `internal/tickets/attachments_auth_test.go`. No new auth test file.

Go unit tests (`internal/workflow/config_test.go`, `internal/tickets/verification_test.go` or a new `attachment_check_test.go`):

- Validation: valid `types`; empty; more than 8; invalid media type; missing
  block; `command` with `attachment`; an attachment-only stage without `execution`
  is valid; budget ignores attachment checks.
- `examples/agency-workflow-qa.yaml` parses and validates.
- Evaluation: passes with a webm uploaded in the current stage. Fails with none, with
  only a PNG, and with a webm uploaded in the previous stage. Passes with `video/*`. Runs before
  command checks: the fake check runner is not called when it fails. Still runs
  when command checks are skipped after an approved review. The result's
  `stdout` and `error` text.
- `ticketoutput`: the stage verification text lists an attachment check.
- CLI (`internal/cli/attachments_test.go`): `.webm`, `.mp4` and `.md` are sent with
  their types without `/etc/mime.types` (the table is consulted first).

Integration (`integration/integration_test.go`, real CLI, Agency and Paseo mock provider):

- Extend "uploads, lists, downloads and deletes attachments": upload a small webm
  fixture (`integration/testdata/qa.webm`, a few KB) with the CLI and check its
  type. Fetch a range with the generated client and compare bytes.
- New: "requires a QA video before a stage with an attachment check moves on". A
  workflow with `qa` (attachment check and human gate): the transition fails with
  the explained error; after the agent uploads the webm, the attempt waits for the
  human gate; the attempt's check result lists the attachment.

UI unit tests (`plugins/paseo-agency-ui/server/attachments.test.ts`):

- `readRange` sends the `Range` header, returns base64 of the 206 body, slices a
  200 from an old server, and rejects a body of the wrong length.
- `normalizeDuration(video)` (`shared/video.ts`, written against a minimal
  element interface so it runs under node; tested in `shared/video.test.ts`): with
  a fake element whose `duration` is `Infinity` until `currentTime` is set past
  the end, it seeks to `1e9`, waits for `seeked`, sets `currentTime` back to 0 and
  resolves with the finite duration. With a finite duration it doesn't touch
  `currentTime`. When `seeked` never comes, it resolves after its timeout.

UI browser test (`plugins/paseo-agency-ui/e2e/board.spec.ts`, new test
"plays a recorded QA video inline and seeks it"):

- Record a 3-second webm of the board at 640×360 inside the test with
  `recordVideo` (no binary in the repository). Upload it with `qa-flow.md` through
  `harness.upload`. Open the ticket, check the row, open **Preview qa-flow.webm**,
  and see "How to test". The test itself never seeks to normalize the duration:
  it waits until the player is shown, then reads the element's state. Assert the
  `<video>` has a `blob:` source, `Number.isFinite(duration)` and
  `duration > 1` (so `Infinity` can't pass), `seekable.end(0)` equals
  `duration`, `currentTime` advances by at least 0.5 s after `play()`, and setting
  `currentTime` to `duration / 2` fires `seeked` within 0.5 s of that (finite)
  target.
- Duration guard: current Chromium reports a finite duration even for a
  `MediaRecorder` file (see [Duration of a webm](#duration-of-a-webm)), so the
  browser test can't produce a real `Infinity` case. The guard is therefore covered
  by a UI unit test instead (below).
- A webm-labelled file that has the EBML magic followed by garbage passes the
  server's check. The player shows "This browser can't play this video." and the
  download action.
- At 390×844, the player fits the window.

QA proof (implement stage): `mise run ui:qa:record -- e2e/qa/attachment-video.qa.ts`
records the new player playing a recorded QA video. The video and its
`attachment-video.md` are attached to ticket 51, so the admin watches it in Paseo
before the PR.

Commands before committing: `mise run check`, `mise run test`,
`mise run generate` (clean diff), `mise run docs:check`, `mise run integration`
and `mise run ui:test:e2e`.

## Known gaps

- The native phone app can't play videos. Paseo gives plugins no video module;
  the row says where to watch.
- Images and Markdown still load in one `attachment.read` message. A large image
  sent through the relay could hit the same frame limit. Moving them to
  `attachment.read-range` is a follow-up.
- Playback starts only when the whole file has loaded (at most 10 chunks).
- No per-ticket or per-project attachment quota.
- CLI flows have no video recorder: a Markdown transcript is the evidence.
- The free-port step of the generic recipe has a small race (close, then bind).
- The awf project's own workflow doesn't get a QA stage; that is the admin's call
  after this ships.
