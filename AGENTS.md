# Project instructions

Use mise for project development tasks. Run `mise install` to install the configured tools and `mise run board:install` to install the board plugin dependencies. Run `mise tasks` for the complete task list.

Important tasks (run from the repository root):

- `mise run build` — build the AWF CLI into `bin/awf`.
- `mise run run -- <args>` — run the AWF CLI with arguments.
- `mise run generate` — run code generation.
- `mise run fmt` — format Go source.
- `mise run check` — check Go formatting and vet, and type-check the board.
- `mise run test` — run Go race tests and board unit tests.
- `mise run go:check` / `mise run go:test` — run Go checks or tests separately.
- `mise run board:check` / `mise run board:test` — run board checks or unit tests separately.
- `mise run board:test:e2e:deps` — install Chromium and its system dependencies.
- `mise run board:test:e2e` — run the board browser integration tests. Pass Playwright arguments after `--`.

Use these tasks instead of invoking Go, npm, or Playwright directly for project workflows. Choose checks and tests appropriate to the changes.
