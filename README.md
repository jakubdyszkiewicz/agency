<p align="center">
  <img src="docs/static/images/logo.svg" alt="Agency logo" width="112" height="112">
</p>

<h1 align="center">Agency</h1>

<p align="center"><strong>Deterministic workflows for agents.</strong></p>

Agency runs your team's process with coding agents. Describe a project's workflows in YAML: the stages, the agent that owns each one, its prompt and the checks that must pass to leave it. Agency moves every ticket through those stages. It starts agents in their own Git worktree through [Paseo](https://paseo.sh), runs your checks, has a second agent review the work, and waits for a human wherever you ask it to, up to a merged pull request.

- **Your process as code.** A Project YAML names your agents (Codex, Claude Code, OpenCode) and lists each workflow's stages, prompts and checks.
- **Verified stages.** Leaving a stage runs your commands in the worker's workspace; failures send the agent back with the output.
- **Agent review and human approval.** A reviewer agent records findings the author must fix or dispute; gates wait for your acceptance.
- **Pull requests to merge.** A PR stage watches GitHub, wakes the agent for CI failures and review comments, and finishes when a human merges.
- **Project leads.** A lead agent can groom the backlog, dispatch tickets and answer workers' questions.
- **Everything traced.** Every ticket has a trace of each stage, agent turn, check and handoff.
- **One server.** A Go binary owns SQLite and the rules; the CLI, the Agency UI plugin for Paseo and every agent use the same HTTP API.

## Documentation

The documentation covers getting started, concepts, guides, and the Project YAML, CLI, environment and HTTP API references. The server does not serve it. Read the Markdown in [`docs/content`](docs/content) or preview the site with live reload while editing `docs/`:

```sh
mise run docs:serve    # http://localhost:1313/
```

The sources are in [`docs/content`](docs/content); start with [Getting started](docs/content/getting-started.md).

## Quick start

[Install a release](docs/content/installation.md) (an archive from GitHub Releases, or the `ghcr.io/jakubdyszkiewicz/agency` Docker image), then:

```sh
agency version

export AGENCY_SIGNING_KEY="$(openssl rand -hex 32)"   # keep it: it signs every token
agency serve &

export AGENCY_TOKEN="$(agency token issue --name operator)"
agency apply -f examples/agency-workflow.yaml
agency ticket create --project example-project --workflow feature --title "Add dark mode"
agency ticket dispatch 1   # needs a Paseo daemon; see Getting started
```

To build from source, run `mise install && mise run ui:install && mise run build`; the executable is `bin/agency`.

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

## License

Agency is licensed under the [Apache License 2.0](LICENSE).
