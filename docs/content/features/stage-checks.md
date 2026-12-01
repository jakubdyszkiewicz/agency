---
title: Stage checks
weight: 1
---

Stage checks run your commands, such as tests and linters, in the worker's workspace when a ticket tries to leave a stage. A second kind, the attachment check, requires evidence such as a QA video to have been uploaded in the stage. A failure blocks the transition and sends the agent back with the output, so "the tests pass" is something Agency observed, not something the agent claimed. Use them on every stage whose output can be tested.

## How it works

A stage's `verification` applies to its outgoing transition, including the final one to `done`.

- Checks run in the ticket's workspace through Paseo, each in a fresh terminal, in order. The first failure stops the run; later checks read `not run`.
- A nonzero exit, a timeout or an unavailable terminal blocks advancement and is recorded. A lost terminal is an error, never a pass.
- Output is stdout and stderr together. Agency keeps the last 32 KiB (from a line start) and marks the output as truncated.
- Checks need a POSIX shell and `base64` on the Paseo host.
- Agent claims and uploaded attachments never count as command results.
- **Attachment checks** need no workspace and always run first, so missing evidence fails at once. They pass when the ticket has an attachment of one of the listed media types that was uploaded in the stage being left, whoever uploaded it. See [human approval](/features/human-approval.md#attachments-and-qa-videos).
- A transition blocks while checks run, up to the checks' timeouts plus five minutes. The attempt keeps running if the client disconnects: the agent runs the same transition again and receives the result of the running attempt. A server restart during verification records the attempt as failed.

**What workers see.** `ticket show` lists what leaving the stage will verify (`stage_verification` in the API), and the last attempt in one line:

```text
Checks: check passed 5.9s · test failed (exit 2) 3.4s · integration not run
```

Workers read every attempt's results with `ticket verification list`, without project-level read access, and need not repeat checks Agency already ran. When a stage has an [agent review](/features/agent-review.md), its checks run when the work goes to the reviewer. After the reviewer approves the same commit they are not run again; the attempt says which one ran them (`checks_from`).

![Verification: attachment checks, command checks, agent review and human gates must pass before advancing.](/diagrams/verification.svg)

## Configure

```yaml
stages:
  - name: implement
    agent: developer
    prompt: Implement the change and commit it.
    verification:
      execution: worker-workspace
      checks:
        - name: test
          kind: command
          command:
            run: mise run test
            timeout: 10m
```

An attachment check instead of `command` is `kind: attachment` with `attachment.types: [video/webm, video/mp4]` (no `execution` needed). Up to 16 checks per stage; timeouts default to `10m`, at most `30m` each and `2h` per stage. A command is limited to about 2 KB; put longer scripts in the repository. All fields are in the [Project YAML reference](/reference/project-yaml.md#command-checks) and [attachment checks](/reference/project-yaml.md#attachment-checks).

## Use

| Command | Purpose |
| --- | --- |
| `agency ticket transition ID` | Leave the stage; runs the checks and prints each result. |
| `agency ticket show ID` | What the stage will verify, and a summary of the last attempt. |
| `agency ticket verification list ID` | Every attempt, oldest first, with the end of the output of failed checks. Add `-o json` for the full output. |

Agents are told to run the transition as one foreground command with a long shell timeout, to read the whole response and, after `409 transition verification is already running`, to wait a few minutes and read **Last transition verification** in `ticket show`. Admins, the project's lead and the ticket's own worker can read the history; the [Agency UI](/features/agency-ui.md) shows it in the **Checks** section. Flags and output formats are in the [CLI reference](/reference/cli.md).

## Limits

- Checks run only in the worker workspace (`execution: worker-workspace`), never on the Agency server.
- A stage that has a [pull request](/features/pull-requests.md) cannot also have `verification`; put checks on the stage before it.
- Agents cannot skip checks: fix the cause and transition again.
- Command checks are shell commands only; there is no conditional or per-file selection. Attachment checks verify only that a file of the right type was attached, not its content.
