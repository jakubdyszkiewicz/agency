---
title: Design a workflow
weight: 1
---

This guide builds one Project YAML in steps, adding a [feature](/features/_index.md) at each. The result is a `feature` workflow in which a developer designs, you approve the design, the developer implements with tests, a reviewer checks the code, and the developer shepherds a pull request to merge. Apply after any step; each one is valid.

## 1. Start with one stage and one agent

```yaml
apiVersion: agency/v1
kind: Project
metadata:
  project: shop
spec:
  repository: github.com/example/shop
  agentRuntime:
    type: paseo
  agents:
    - name: developer
      provider:
        kind: codex
        codex: {}
      prompt: |
        Follow AGENTS.md. Commit your work before requesting a transition.
        When Agency returns next_action yield, end your turn immediately.
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
          prompt: Implement the change and add tests.
```

`repository` identifies the Paseo project, `agents` names who can work, and each stage picks one with its own prompt. Prompts are read from the latest applied YAML, so editing and applying again changes the guidance of running tickets. See [concepts](/concepts.md).

## 2. Add a design stage and approve it

Put the thinking first and gate it on a person ([Human approval](/features/human-approval.md)):

```yaml
        - name: design
          agent: developer
          prompt: Write a short design with acceptance criteria and commit it.
          verification:
            gates:
              - name: design-approval
        - name: implement
          # as in step 1
```

The ticket now waits for `agency ticket accept` (or **Accept stage** in the UI) before it reaches `implement`.

## 3. Check the implementation

Run the tests when the developer tries to leave `implement` ([Stage checks](/features/stage-checks.md)):

```yaml
          verification:
            execution: worker-workspace
            checks:
              - name: test
                kind: command
                command:
                  run: mise run test
                  timeout: 15m
```

Add this under `implement`. A failing check sends the agent back with the output.

## 4. Add a reviewer

A second agent reviews after the checks pass ([Agent review](/features/agent-review.md)). Declare it with its own provider, and add a `review` block next to `checks`:

```yaml
    - name: reviewer
      provider:
        kind: claude
        claude: {}
      prompt: You review work. Never change files or transition the ticket.
```

```yaml
            review:
              maxRounds: 3
              reviewers:
                - name: code-review
                  agent: reviewer
                  prompt: Check correctness, tests and consistency with the codebase.
```

## 5. Finish with a pull request

Add a last stage ([Pull request babysitting](/features/pull-requests.md)). Command checks, review and gates stay on `implement`; a PR stage cannot have its own:

```yaml
        - name: pull-request
          agent: developer
          prompt: Open a PR using the repository template and address review feedback.
          pullRequest:
            maxRounds: 20
```

Remember the Agency server's read-only GitHub token.

## 6. Optional: a lead and retros

Add a lead agent to groom and dispatch ([Project lead](/features/project-lead.md)) and ask for retrospectives when tickets finish ([Retros](/features/retros.md)):

```yaml
  lead:
    agent: lead   # an agent no stage uses
  retro:
    enabled: true
```

## The result

All steps together (the lead is optional):

```yaml
apiVersion: agency/v1
kind: Project
metadata:
  project: shop
spec:
  repository: github.com/example/shop
  agentRuntime:
    type: paseo
  agents:
    - name: developer
      provider:
        kind: codex
        codex: {}
      prompt: |
        Follow AGENTS.md. Commit your work before requesting a transition.
        When Agency returns next_action yield, end your turn immediately.
    - name: reviewer
      provider:
        kind: claude
        claude: {}
      prompt: You review work. Never change files or transition the ticket.
    - name: lead
      provider:
        kind: claude
        claude: {}
      prompt: Groom features with the admin before creating tickets.
  lead:
    agent: lead
  retro:
    enabled: true
  workflows:
    feature:
      stages:
        - name: design
          agent: developer
          prompt: Write a short design with acceptance criteria and commit it.
          verification:
            gates:
              - name: design-approval
        - name: implement
          agent: developer
          prompt: Implement the change and add tests.
          verification:
            execution: worker-workspace
            checks:
              - name: test
                kind: command
                command:
                  run: mise run test
                  timeout: 15m
            review:
              maxRounds: 3
              reviewers:
                - name: code-review
                  agent: reviewer
                  prompt: Check correctness, tests and consistency with the codebase.
        - name: pull-request
          agent: developer
          prompt: Open a PR using the repository template and address review feedback.
          pullRequest:
            maxRounds: 20
```

Stage order is the route: `backlog → design → implement → pull-request → done`. Verification runs when leaving a stage: the gate on `design`; checks, then review on `implement`; the PR watch on `pull-request`. The developer owns every stage, so its session and workspace continue. Giving a stage another agent adds a handoff in the same workspace.

Apply it and run a ticket:

```sh
agency apply -f project.yaml
agency ticket create --project shop --workflow feature --title "Add dark mode"
agency ticket dispatch 1
```

Downloadable variants of the steps are in [Examples](/guides/examples.md); every field is in the [Project YAML reference](/reference/project-yaml.md).
