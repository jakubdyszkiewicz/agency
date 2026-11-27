# Agency

**Workflows for agents. Control for you.**

Agency runs your team's process with coding agents. Describe a project's workflows in YAML: the stages, the agent that owns each one, its prompt and the checks that must pass to leave it. Agency moves every ticket through those stages. It starts agents in their own Git worktree through [Paseo](https://paseo.sh), runs your checks, has a second agent review the work, and waits for a human wherever you ask it to, up to a merged pull request.

- **Your process as code.** A Project YAML names your agents (Codex, Claude Code, OpenCode) and lists each workflow's stages, prompts and checks.
- **Verified stages.** Leaving a stage runs your commands in the worker's workspace; failures send the agent back with the output.
- **Agent review and human approval.** A reviewer agent records findings the author must fix or dispute; gates wait for your acceptance.
- **Pull requests to merge.** A PR stage watches GitHub, wakes the agent for CI failures and review comments, and finishes when a human merges.
- **Project leads.** A lead agent can groom the backlog, dispatch tickets and answer workers' questions.
- **Everything traced.** Every ticket has a trace of each stage, agent turn, check and handoff.
- **One server.** A Go binary owns SQLite and the rules; the CLI, the Agency UI plugin for Paseo and every agent use the same HTTP API.

## Documentation

The documentation covers getting started, concepts, guides, and the Project YAML, CLI, environment and HTTP API references. Every `agency serve` publishes it for its own version at `/docs/`, for example <http://127.0.0.1:8080/docs/>. To preview it with live reload while editing `docs/`:

```sh
mise run docs:serve    # http://localhost:1313/
```

The sources are in [`docs/content`](docs/content); start with [Getting started](docs/content/getting-started.md).

## Quick start

With [mise](https://mise.jdx.dev/) installed:

```sh
mise install && mise run ui:install && mise run build

export AGENCY_SIGNING_KEY="$(openssl rand -hex 32)"   # keep it: it signs every token
./bin/agency serve &

export AGENCY_TOKEN="$(./bin/agency token issue --name operator)"
./bin/agency apply -f examples/agency-workflow.yaml
./bin/agency ticket create --project example-project --workflow feature --title "Add dark mode"
./bin/agency ticket dispatch 1   # needs a Paseo daemon; see Getting started
```

[Getting started](docs/content/getting-started.md) explains each step, and [Running Agency](docs/content/guides/operations.md) sets up a persistent server.

## Development

Run project tasks through mise; `mise tasks` lists them all.

```sh
mise run check          # Go formatting, vet and lint, UI type-check
mise run test           # Go race tests and UI unit tests
mise run generate       # API code, the UI client and the CLI reference
mise run integration    # Docker-based server, CLI and Paseo tests
mise run ui:test:e2e    # UI browser tests
mise run docs:check     # build the docs and check their links
```

See [Contributing](docs/content/contributing/_index.md) for the architecture, the test suites and the [Compose development environment](docs/content/contributing/dev-stack.md). Design notes are kept in [`docs/design`](docs/design).
