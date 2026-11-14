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
- `mise run board:test:e2e:if-changed` — run `board:test:e2e` only when the branch changes something the board or its e2e stack depends on (the board, `openapi/`, server Go code, docs, compose and build files); otherwise print `skipped: no board changes` and exit 0. It compares committed changes with the merge base of `origin/main` (override with `AWF_BASE_BRANCH`), never fetches, and runs the tests if no merge base exists. Intended as a stage verification check.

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
`mise run integration` builds `awf` on the host (with your Go caches and the
docs site embedded) and the images copy it; keep `integration/Dockerfile.awf`
in step with the last stage of `Dockerfile`. Specs leave their tickets and
worktrees behind (the stack is torn down per run), so cleanup never deletes
tickets; it fails only for the spec's Paseo project and files, and never hides
the spec's own failure. Worker token rules (when a token turns 403 after a
handoff, reviewer token reuse) are documented at `agentEnv` in
`integration/integration_test.go`: wait for the handoff with `waitForTurn`
before acting as the next agent. Go tests use `internal/testenv` in a
`TestMain`, so none reaches a real Paseo daemon or AWF server.
`TestEveryTestPackageUsesTestenv` in `internal/testenv/guard_test.go` enforces
it for every package with tests and lists the exempt ones with reasons; add
a `main_test.go` like `internal/server/main_test.go` to a new package.

`mise run e2e` runs on-demand E2E tests in `e2e/` with real OpenCode agents
(see `e2e/README.md`). They are not deterministic and call a paid model, so
run them only when asked or when changing what agents
are told or how they drive AWF.

## Pitfalls for agents

- **Schema migrations** (`migrate()` in `internal/tickets/store.go`): a new
  schema version needs the `version > N` guard raised
  (`unsupported database version`), the previous `version == N-1` branch to set
  the new version, and the migration tests that drop and re-add columns
  updated. Missing the guard fails many tests with "unsupported database
  version".
- **Board browser tests**: run one spec with
  `mise run board:test:e2e -- -g "title"` (or `-- e2e/board.spec.ts:LINE`; both
  were verified to select a single spec). react-native-web does not render
  `aria-expanded="false"`, so assert whether content is visible, as existing
  specs do.
- **Long commands**: `mise run integration` (about a minute locally, up to
  10 minutes under load), `mise run board:test:e2e` (a few minutes) and
  `awf ticket transition` (several minutes, it runs the stage checks) can
  exceed a short shell timeout. Run each as a single foreground command with a
  shell timeout long enough for it (up to 40 minutes), not chained with other
  commands. If the shell tool stops `awf ticket transition`, run it again: it
  waits for the running attempt. If `mise run integration` fails during a
  Docker image build with a truncated log, retry it once before investigating.
- **Generated files:** resolve merge conflicts in `internal/api/api.gen.go`, the board's generated client and `docs/cli.md` by taking either side and running `mise run generate`, never by hand. `mise run generate` regenerates the API code before it compiles anything, so it succeeds even when Go code already uses a new spec field.
- **Agent environment**: agent containers (isodev) have no `paseo` CLI or
  daemon even though agents run under Paseo. Tests involving Paseo must use
  fakes or the integration suite's mock provider.
- **Host script tests**: scripts in `scripts/` are tested with Go tests in
  `scripts/` (see `scripts/install_board_test.go`) against a sandboxed mise:
  separate `HOME`, `MISE_DATA_DIR` and `MISE_CONFIG_DIR`,
  `MISE_TRUSTED_CONFIG_PATHS` set to the test repository, and auto-install
  turned off (`MISE_AUTO_INSTALL=false`).

## Feature documentation

Every implemented feature must include a documentation update in the same change. Before considering the feature complete, update the relevant guides and features/concepts documentation under `docs/`, along with affected Project YAML fields, environment variables, examples, and diagrams. Keep `README.md` and site navigation current when adding or changing entry points.

Regenerate the CLI reference with `mise run docs:generate` for command or flag changes; do not edit `docs/cli.md` by hand. API reference changes must follow the OpenAPI workflow below. Run `mise run docs:check` to build the documentation site and validate its links and assets. Verify that documented YAML examples can be applied and that diagrams reflect the implemented behavior.

## API changes

Treat `openapi/openapi.yaml` as the source of truth for the server API. Start every API contract change by updating the OpenAPI spec, then run `mise run generate` to regenerate the Go server and client code and the board's TypeScript client. Include the generated changes alongside the spec and update the implementation and consumers to match. Do not edit generated files by hand.

## Pull requests

Follow recent merged PRs (for example #26–#29; `gh pr view N`):

- Title: one imperative sentence describing the behavior change, without a ticket prefix.
- Body: a short paragraph on the problem and cause, then bullets by area (behavior, API, database, docs, tests), and a "Known gap" paragraph if something was left out.
- `Ticket: awf #N` on its own line after the description, where N is the ticket ID.
- Attribution line (`🤖 Generated with [Claude Code](https://claude.com/claude-code)`) last.
