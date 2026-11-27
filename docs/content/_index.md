---
title: Agency
layout: hextra-home
# Every page uses the docs layout, so the sidebar shows the whole site.
cascade:
  type: docs
---

<div style="display: flex; flex-wrap: wrap; align-items: center; gap: 3rem; width: 100%; margin-bottom: 4rem;">
<div style="flex: 1 1 420px; min-width: 0;">

<div class="hx:mt-6 hx:mb-6">
{{< hextra/hero-badge link="https://github.com/jakubdyszkiewicz/agency" >}}
  <span>Open source · Go server · Runs agents through Paseo</span>
  {{< icon name="arrow-circle-right" attributes="height=14" >}}
{{< /hextra/hero-badge >}}
</div>

<div class="hx:mb-6">
{{< hextra/hero-headline >}}
  Workflows for agents.&nbsp;<br class="hx:sm:block hx:hidden" />Control for you.
{{< /hextra/hero-headline >}}
</div>

<div class="hx:mb-10">
{{< hextra/hero-subtitle >}}
  Describe your team's process in YAML. Agency moves every ticket through your stages with coding agents, runs your checks, asks a second agent to review the work and waits for a human where it matters.
{{< /hextra/hero-subtitle >}}
</div>

<div style="display: flex; flex-wrap: wrap; gap: 0.75rem; margin-bottom: 1.5rem;">
{{< hextra/hero-button text="Get started" link="getting-started" >}}
{{< hextra/hero-button text="How it works" link="concepts" style="background: transparent; color: inherit; box-shadow: inset 0 0 0 1px rgba(127,127,127,.4);" >}}
</div>

<div class="agency-hero-code" style="max-width: 36rem;">

```sh
agency apply -f project.yaml
agency ticket create --project shop --workflow feature \
  --title "Add dark mode"
agency ticket dispatch 12
```

</div>

</div>
<div style="flex: 1 1 460px; min-width: 0;">
  <img src="images/hero.svg" alt="An illustration of tickets moving through backlog, design, implement, review and done, with agents, checks and a human approval." style="width: 100%; border-radius: 14px; box-shadow: 0 25px 50px -12px rgba(2, 44, 34, 0.55);" />
</div>
</div>

{{< hextra/feature-grid >}}
  {{< hextra/feature-card
    title="Your process, as code"
    icon="document-text"
    subtitle="A Project YAML names your agents and lists each workflow's stages, prompts and checks. Apply it like any other config; tickets follow it from backlog to done."
    link="reference/project-yaml"
    style="background: radial-gradient(ellipse at 50% 80%,rgba(16,185,129,0.16),hsla(0,0%,100%,0));"
  >}}
  {{< hextra/feature-card
    title="An agent per stage"
    icon="sparkles"
    subtitle="Codex, Claude Code and OpenCode work in their own Git worktree. When the next stage belongs to another agent, Agency hands the ticket over in the same workspace."
    link="concepts#named-agents-and-isolated-work"
    style="background: radial-gradient(ellipse at 50% 80%,rgba(168,85,247,0.15),hsla(0,0%,100%,0));"
  >}}
  {{< hextra/feature-card
    title="Checks that can't be skipped"
    icon="badge-check"
    subtitle="Leaving a stage runs your commands in the worker's workspace. A failing test sends the agent back with the output, not a guess."
    link="guides/workflows#check-failures"
    style="background: radial-gradient(ellipse at 50% 80%,rgba(56,189,248,0.15),hsla(0,0%,100%,0));"
  >}}
  {{< hextra/feature-card
    title="Agents review agents"
    icon="chat-alt-2"
    subtitle="A reviewer agent reads the committed work and records findings. The author fixes or disputes them, and disagreements come to you."
    link="guides/workflows#agent-review"
  >}}
  {{< hextra/feature-card
    title="Humans where it matters"
    icon="hand"
    subtitle="Gate any stage on your approval, answer agents' questions, or let a project lead agent groom the backlog and dispatch work for you."
    link="guides/project-leads"
  >}}
  {{< hextra/feature-card
    title="All the way to merge"
    icon="code"
    subtitle="A pull request stage watches GitHub, wakes the agent for failing CI and new review comments, and finishes the ticket when a human merges."
    link="guides/pull-requests"
  >}}
  {{< hextra/feature-card
    title="See everything it did"
    icon="chart-bar"
    subtitle="Every ticket has a trace: stages, agent turns, checks, handoffs and GitHub calls, with timings and failures, in the CLI and the UI."
    link="guides/ticket-traces"
  >}}
  {{< hextra/feature-card
    title="A live board in Paseo"
    icon="view-boards"
    subtitle="The Agency UI plugin shows tickets by stage, links agent threads, and lets you dispatch, accept and answer without leaving Paseo."
    link="guides/ui"
  >}}
  {{< hextra/feature-card
    title="One server, one database"
    icon="database"
    subtitle="A single Go binary owns SQLite and the rules. The CLI, the UI and every agent use the same HTTP API with scoped tokens."
    link="reference/api"
  >}}
{{< /hextra/feature-grid >}}

<div class="agency-section-title">
  <p>From ticket to done</p>
  <p>The workflow you describe is the workflow your agents follow.</p>
</div>

<div class="agency-steps">
  <div><strong>Describe</strong><p>Apply a Project YAML with your agents, stages, prompts and checks.</p></div>
  <div><strong>Dispatch</strong><p>Agency creates a Git worktree and starts the first stage's agent in it.</p></div>
  <div><strong>Verify</strong><p>Each transition runs your checks, an agent review and, if you want, your approval.</p></div>
  <div><strong>Hand off</strong><p>The next stage's agent picks up the same workspace, until the ticket is done or merged.</p></div>
</div>

<div style="width: 100%; margin-top: 3rem;">
  <img class="agency-diagram" src="diagrams/workflow.svg" alt="Ticket lifecycle: backlog, design, implement, test, done. The developer continues between design and implement, then hands off to the tester in the same worktree." />
</div>

<div class="agency-section-title">
  <p>Works with the tools you already use</p>
  <p>Paseo · Codex · Claude Code · OpenCode · Git worktrees · GitHub · SQLite · mise</p>
</div>
