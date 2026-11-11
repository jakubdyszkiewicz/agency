# Project examples

Download or copy an example, adapt its project name and `spec.repository` (and override the Paseo project key only if needed), then apply it:

```sh
awf apply -f project.yaml
awf project show example-project
```

Provider availability and model settings depend on your Paseo configuration. Checks run in the target repository, so replace commands to match that project's tooling.

| Example | Use it for |
| --- | --- |
| [Basic agent workflow](../examples/awf-workflow.yaml) | Design and implementation using a named worker. |
| [Command checks](../examples/awf-workflow-commands.yaml) | Verify work with commands before leaving a stage. |
| [Human acceptance](../examples/awf-workflow-human.yaml) | Require a human decision before advancement. |
| [Multiple agents](../examples/awf-workflow-agents.yaml) | Hand work from a developer to a tester. |
| [Project lead](../examples/awf-workflow-lead.yaml) | Configure a dedicated lead alongside workflow workers. |
| [Pull request stage](../examples/awf-workflow-pull-request.yaml) | Maintain a GitHub PR until human merge, with bounded wake-up rounds. |
| [Agent review](../examples/awf-workflow-review.yaml) | Review committed work with a separate reviewer, followed by human acceptance. |

The [Project YAML reference](project-yaml.md) covers supported fields and limits. The [quickstart](quickstart.md) includes a minimal manual workflow with no runtime dependencies.
