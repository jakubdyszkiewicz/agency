---
title: Real-agent E2E tests
weight: 3
---

These tests run Agency with real coding agents instead of Paseo's mock provider.
They check that a real model can follow Agency's instructions: claim a stage,
commit work, transition, react to failing checks, hand off, wait for gates, ask
questions and pass reviews.

Agents are not deterministic and every run calls a paid model, so the suite is
**not part of** `mise run integration`. Run it on demand:

```sh
mise run e2e
mise run e2e -- --label-filter=smoke     # one scenario
mise run e2e -- --flake-attempts=2       # retry a spec once before failing it
```

Docker is required. The default model is OpenCode Go's
`opencode-go/glm-5.3-flash`.

## Credentials

`e2e/run.sh` uses `OPENCODE_API_KEY` if it is set. Otherwise it reads the
OpenCode Go key from the host's OpenCode login
(`${XDG_DATA_HOME:-~/.local/share}/opencode/auth.json`, entry `opencode-go`).
Run `opencode auth login` and choose OpenCode Go if neither exists. Only that
key goes into the containers, as `OPENCODE_API_KEY`; other logins in
`auth.json` stay on the host. Agents can read their own environment, so the
key can appear in a transcript if a model prints it.

## How it works

`run.sh` builds the integration image with the OpenCode CLI added
(`e2e/Dockerfile`), creates a signing key and an admin token, and runs Ginkgo
with the `e2e` build tag. Each spec starts its **own** Agency server and Paseo
daemon on a private Docker network. A few seconds of startup are small next to
minutes of agent work, and per-spec stacks keep parallel specs apart and make
cleanup trivial.

The Paseo container runs `integration/runtime.mjs` with
`AGENCY_TEST_PROVIDERS=opencode`, which enables that provider and fails startup if
Paseo cannot use it. Agents use `mode: full-access`, which Paseo maps to
OpenCode's build agent with tool permission prompts auto-approved, so nothing
waits for a person.

## Writing specs

- Assert on what Agency and Git record: stage, status, gates, questions, reviews,
  the number and model of sessions, and committed files. Never assert on the
  model's wording.
- Make the scenario's success checkable by a command, for example a check
  script, a file's committed content, or running the agent's script.
- Wait with `s.await(id, what, condition)`. It fails early when the ticket
  fails, ends, or stays idle (`awaiting_input` or `awaiting_gate`) longer than
  the stall timeout in a state the condition does not accept.
- Workflows live in `testdata/`; `PROJECT_KEY` and `MODEL` are replaced per
  stack. Give every scenario a label so it can run alone.
- Keep tasks small. A cheap, fast model should finish each one in a few minutes.

## Settings

| Variable | Default | Meaning |
| --- | --- | --- |
| `AGENCY_E2E_MODEL` | `opencode-go/glm-5.3-flash` | OpenCode model for every agent |
| `OPENCODE_API_KEY` | from host `auth.json` | OpenCode Go key |
| `AGENCY_E2E_PROCS` | `3` | specs run in parallel |
| `AGENCY_E2E_TIMEOUT` | `10m` | limit for each wait on agent progress |
| `AGENCY_E2E_STALL_TIMEOUT` | `90s` | how long a ticket may sit idle unexpectedly |
| `AGENCY_E2E_SUITE_TIMEOUT` | `1h` | Ginkgo suite timeout |
| `AGENCY_E2E_ARTIFACTS` | `.e2e/<timestamp>` | where run artifacts go |

## Artifacts

Every spec writes a directory under the artifacts path, for passing specs too:

- `result.txt`: spec state, duration, model and failure message
- `timeline.txt`: each ticket stage, status and reason change the spec observed
- `ticket-<id>.json` and `ticket-<id>-reviews.json`
- `agent-<id>.log`: the agent's transcript (`paseo logs`)
- `agent-<id>.json`: provider, model, mode and last-turn usage
- `git.txt`: every branch's commits with file stats
- `agency.log` and `paseo.log`: service logs

Read the transcripts when a spec fails. They show whether Agency broke, its
instructions were unclear, or the model made a mistake.
