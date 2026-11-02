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
- `mise run integration` — run the parallel Docker-based server and CLI integration tests.
- `mise run board:check` / `mise run board:test` — run board checks or unit tests separately.
- `mise run board:test:e2e:deps` — install Chromium and its system dependencies.
- `mise run board:test:e2e` — run the board browser integration tests. Pass Playwright arguments after `--`.

Use these tasks instead of invoking Go, npm, or Playwright directly for project workflows. Choose checks and tests appropriate to the changes.

Extend `integration/` for new server and CLI behavior that can be exercised without an agent runtime. Specs use isolated containers and the real CLI; use generated OpenAPI Go models for API-shaped output. Docker is required.

## API changes

Treat `openapi/openapi.yaml` as the source of truth for the server API. Start every API contract change by updating the OpenAPI spec, then run `mise run generate` to regenerate the Go server and client code and the board's TypeScript client. Include the generated changes alongside the spec and update the implementation and consumers to match. Do not edit generated files by hand.
