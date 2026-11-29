---
title: Project examples
linkTitle: Examples
weight: 3
---

Download or copy an example, adapt its project name and `spec.repository` (and override the Paseo project key only if needed), then apply it:

```sh
agency apply -f project.yaml
agency project show example-project
```

Provider availability and model settings depend on your Paseo configuration. Checks run in the target repository, so replace commands to match that project's tooling.

| Example | Use it for |
| --- | --- |
| [Basic agent workflow](/examples/agency-workflow.yaml) | Design and implementation using a named worker. |
| [Command checks](/examples/agency-workflow-commands.yaml) | Verify work with commands before leaving a stage. |
| [Human acceptance](/examples/agency-workflow-human.yaml) | Require a human decision before advancement. |
| [Multiple agents](/examples/agency-workflow-agents.yaml) | Hand work from a developer to a tester. |
| [Project lead](/examples/agency-workflow-lead.yaml) | Configure a dedicated lead alongside workflow workers. |
| [Pull request stage](/examples/agency-workflow-pull-request.yaml) | Maintain a GitHub PR until human merge, with bounded wake-up rounds. |
| [QA video](/examples/agency-workflow-qa.yaml) | A `qa` stage where the agent records and attaches a video of the changed flow, required by an attachment check, then a human gate. |
| [Agent review](/examples/agency-workflow-review.yaml) | Review committed work with a separate reviewer, followed by human acceptance. |

The [Project YAML reference](/reference/project-yaml.md) covers supported fields and limits. [Design a workflow](/guides/design-a-workflow.md) builds one step by step, and the [quick start](/getting-started.md) runs a single ticket.
