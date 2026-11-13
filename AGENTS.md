# Project instructions

Use mise for project development tasks. Run `mise install` to install the configured tools and `mise run board:install` to install the board plugin dependencies. Run `mise tasks` for the complete task list.

Important tasks (run from the repository root):

- `mise run build` — build the AWF CLI into `bin/awf`.
- `mise run run -- <args>` — run the AWF CLI with arguments.
- `mise run generate` — regenerate API code and CLI reference docs.
- `mise run docs:generate` — regenerate `docs/cli.md` from CLI help; include this diff with command or flag changes.
- `mise run fmt` — format Go source.
- `mise run check` — check Go formatting and vet, and type-check the board.
- `mise run test` — run Go race tests and board unit tests.
- `mise run go:check` / `mise run go:test` — run Go checks or tests separately.
- `mise run integration` — run parallel Docker-based AWF, CLI and Paseo mock-provider integration tests. With no arguments it runs every spec; pass Ginkgo flags after `--` to run a subset, for example `mise run integration -- --focus retro`.
- `mise run board:check` / `mise run board:test` — run board checks or unit tests separately.
- `mise run board:test:e2e:deps` — install Chromium and, only when it cannot start, its system libraries (needs root and apt). `board:test:e2e` runs it automatically; call it directly only to prepare ahead.
- `mise run board:test:e2e` — run the board browser integration tests. Pass Playwright arguments after `--`.

Use these tasks instead of invoking Go, npm, or Playwright directly for project workflows. Choose checks and tests appropriate to the changes.

The repository has no CI. Before committing, run the checks and tests for the
change locally, including `mise run generate` with a clean `git diff` for API,
CLI or docs changes, `mise run integration` for server/CLI changes, and
`mise run board:test:e2e` for board changes.

Extend `integration/` for server/CLI contracts and runtime lifecycle coverage.
Specs use a disposable Compose stack with AWF, Paseo's mock provider and the real
CLI; each spec has isolated project and repository data. Restart tests use
separate containers. Use generated OpenAPI Go models for API-shaped output.
Docker is required.
Real-model E2E tests are not part of this suite.

`mise run e2e` runs on-demand E2E tests in `e2e/` with real OpenCode agents
(see `e2e/README.md`). They are not deterministic and call a paid model, so
run them only when asked or when changing what agents
are told or how they drive AWF.

## Feature documentation

Every implemented feature must include a documentation update in the same change. Before considering the feature complete, update the relevant guides and features/concepts documentation under `docs/`, along with affected Project YAML fields, environment variables, examples, and diagrams. Keep `README.md` and site navigation current when adding or changing entry points.

Regenerate the CLI reference with `mise run docs:generate` for command or flag changes; do not edit `docs/cli.md` by hand. API reference changes must follow the OpenAPI workflow below. Run `mise run docs:check` to build the documentation site and validate its links and assets. Verify that documented YAML examples can be applied and that diagrams reflect the implemented behavior.

## API changes

Treat `openapi/openapi.yaml` as the source of truth for the server API. Start every API contract change by updating the OpenAPI spec, then run `mise run generate` to regenerate the Go server and client code and the board's TypeScript client. Include the generated changes alongside the spec and update the implementation and consumers to match. Do not edit generated files by hand.
