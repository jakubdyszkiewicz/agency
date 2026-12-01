# Contributing

This page is for people changing Agency. To use it, start with the [documentation](https://agency.dyszkiewicz.me/): [Installation](https://agency.dyszkiewicz.me/installation/), [Quick start](https://agency.dyszkiewicz.me/getting-started/), [Concepts](https://agency.dyszkiewicz.me/concepts/), [Features](https://agency.dyszkiewicz.me/features/) and [Guides](https://agency.dyszkiewicz.me/guides/).

Run project tasks through mise from the repository root:

```sh
mise install
mise run ui:install
mise tasks
mise run build
mise run check
mise run test
```

`go:check` / `go:test` and `ui:check` / `ui:test` run the corresponding checks separately, and `go:lint` runs golangci-lint with the rules in `.golangci.yml` (part of `mise run check`): among them, depguard keeps the allowed dependencies and the package layering (foundation, domain, server, CLI). Go tests use the race detector. SQLite uses the pure Go `modernc.org/sqlite` driver, so no C compiler or SQLite installation is needed. The Go tests drive CLI requests against an HTTP server with a real temporary database, including restarts, schema migrations, workflow replacement, transitions and failures. Container integration coverage requires Docker and runs through `mise run integration`; real-model E2E tests are not part of that suite. Its specs run in parallel against one shared Agency server and Paseo daemon, with one Ginkgo process per CPU Docker can use by default; set `AGENCY_INTEGRATION_PROCS` to override it, and pass Ginkgo flags in `GINKGO_FLAGS`, for example `GINKGO_FLAGS=--focus=review.loop mise run integration`. To run a subset, pass Ginkgo flags after `--`, for example `mise run integration -- --focus retro`; with no arguments the whole suite runs, as in Agency's verification check. Specs use the [Go Paseo SDK](https://github.com/jakubdyszkiewicz/paseo-go-sdk) (a released module; SDK changes and protocol regeneration happen in its repository) to prepare and inspect the daemon, which Compose publishes on a loopback port. The Dockerfiles keep Go module and build caches between builds, which needs BuildKit (Compose always uses it). `mise run e2e` runs [real-agent E2E tests](e2e/README.md) on demand: real OpenCode agents work tickets through Agency, so the tests are not deterministic, call a paid model, and run only when asked. See [the Compose development environment](dev/README.md) and [UI browser tests](plugins/paseo-agency-ui/e2e/README.md).

GitHub Actions runs every suite except the real-model E2E tests. `.github/workflows/release.yml` runs `mise run check` and `mise run test` on every push to `main`, pull request and tag, and builds a GoReleaser snapshot of the archives and images. `.github/workflows/ci.yml` runs on every push to `main` and pull request: it fails when `mise run generate` changes any file, and runs `mise run integration` and `mise run ui:test:e2e`. CI is a backstop, so still run the relevant checks locally before committing: `mise run check` and `mise run test`, `mise run generate` followed by a clean `git diff` for API, CLI or documentation changes, `mise run integration` for server and CLI changes, and `mise run ui:test:e2e` for UI changes.

`mise run ui:test:e2e` first runs `ui:test:e2e:deps` (`scripts/prepare-ui-e2e.sh`), so no manual step is needed. It installs the Chromium build pinned by `@playwright/test` into Playwright's browser cache (`~/.cache/ms-playwright`, or `PLAYWRIGHT_BROWSERS_PATH`), which does nothing when it is present. It then launches headless Chromium once (about a second, no apt commands); only when that fails does it run `npx playwright install-deps chromium` to install the system libraries, which needs root and apt, so the first run in a new container takes longer. Without root or apt it fails at once with instructions to install the libraries yourself.

`mise run ui:test:e2e:if-changed` runs those tests only when the branch changes something the UI or its e2e stack depends on (the UI plugin, `openapi/`, server Go code and modules, docs, and the compose and build files); otherwise it prints `skipped: no UI changes` and exits 0. It compares committed changes with the merge base of `origin/main` (set `AGENCY_BASE_BRANCH` to use another base), never fetches, and runs the tests when no merge base is found. It is meant as a stage verification check.

Run long commands (`integration`, `ui:test:e2e`, `agency ticket transition`) as a single foreground command with a shell timeout long enough for them.

### Container integration tests

`mise run integration` builds `agency` on the host, copies it into an Agency image and an integration Paseo image (Paseo 0.18.1 with its scripted mock provider), and starts a disposable, uniquely named Compose stack. Agency and Paseo run in separate containers. Each spec gets its own Agency project, Git repository and temporary files, and runs the real CLI inside the container. Specs leave their tickets and worktrees behind; the whole stack is removed after the run, even when tests fail. Specs that restart a service use their own pair of containers, so they cannot interrupt parallel specs. The suite is not part of `go test ./...`.

## Architecture

The Go server owns SQLite and applies workflow and authorization rules. The CLI performs data operations over HTTP. The Agency UI plugin consumes the same generated API client. Paseo manages projects, worktrees, agent sessions, and command execution; Agency tracks their association to tickets.

`openapi/openapi.yaml` is the source of truth for the API. The server validates requests against the embedded contract, and the CLI and the Agency UI use clients generated from it (the Go generator is pinned in `internal/api/generate.go`, the TypeScript generator in the UI package). Start API contract changes there, then run `mise run generate` (after `mise run ui:install`). Include generated Go server/client and UI TypeScript client changes with the contract; do not edit generated files by hand. Extend `integration/` for runtime and CLI/server contracts.

## Cutting a release

Releases are built by GoReleaser (`.goreleaser.yaml`) from the workflow above. To release, make sure `main` has the commit you want, then tag it and push the tag:

```sh
git tag v0.1.0 && git push origin v0.1.0
```

On a `v*` tag the workflow publishes the Linux and macOS archives (amd64 and arm64) with checksums and generated release notes to GitHub Releases, and the multi-arch image to `ghcr.io/jakubdyszkiewicz/agency` tagged `0.1.0`, `0.1` and `latest`. The image has the same runtime stage as the `Dockerfile`, built from the released binaries with `Dockerfile.prebuilt`, which the integration suite also uses. After the first push, make the ghcr package public in the repository owner's package settings.

`mise run snapshot` builds everything locally into `dist/` without publishing (`goreleaser check`, which validates the configuration, is part of `mise run check`). Building the arm64 image needs QEMU emulation for Docker (`docker run --privileged --rm tonistiigi/binfmt --install arm64`).

## Documentation site

```sh
mise run docs:check
mise run docs:serve
mise run docs:build
```

`docs:serve` serves the site on port 1313 and renders it in memory. `docs:build` writes the site for publishing into `docs/public/`, with the base URL from `docs/hugo.yaml`. Every push to `main` builds and checks the site and publishes it to GitHub Pages at <https://agency.dyszkiewicz.me/> through `.github/workflows/docs.yml`; pull requests only build and check it. The `agency` binary does not embed or serve the site, and builds with Go alone. The site uses locally installed assets and makes no CDN requests. Search indexes the built documentation. `docs:check` validates local links and anchors in built pages.

Edit Markdown under `docs/content/` and the site configuration in `docs/hugo.yaml`. The build also publishes runnable example downloads. Documentation is organized as Concepts (the building blocks), Features (one page per feature, all following the template in `AGENTS.md`), Guides (task recipes) and Reference. Contributor material lives in this file and the READMEs next to the code, not on the site.

## Generated references

`mise run docs:generate` regenerates `docs/content/reference/cli.md` from command synopses and live flag help. `docs:check` runs it automatically. Include its diff when commands or flags change. Existing Go tests reject stale CLI docs.

The API endpoint index and explorer are built directly from `openapi/openapi.yaml`. Rebuild the site after changing the contract. The explorer includes all operations, request bodies, parameters, responses, and component schemas; no separate endpoint list is maintained by hand.

The Project YAML reference follows `internal/workflow/config.go`. Update it when parser fields or validation change. Example YAML documents in `examples/` are copied to the site at build time.
