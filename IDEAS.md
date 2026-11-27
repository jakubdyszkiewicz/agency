# Ideas

Improvements that were measured or discussed but deliberately not done yet,
with what is known about them. Remove an entry when it is done or rejected.

## Build the integration binary on the host

The integration images compile `agency` inside Docker. BuildKit cache mounts
(`/go/pkg/mod` and `/root/.cache/go-build`) keep that fast after the first
build: a rebuild after a Go change takes about 3 seconds. Only the first build
on a machine compiles everything, about 20 seconds.

The host's Go caches (`GOMODCACHE`, `GOCACHE`) are not available to the Docker
build, because BuildKit sees only the build context and its own cache mounts.
Mounting the host cache as a build context does not work well: such mounts
discard writes, Go needs a writable cache, the cache can be gigabytes, and its
entries rarely match. The host and the image differ in the Go patch version
and in `CGO_ENABLED`, and a macOS host caches darwin builds.

Instead, `integration/run.sh` could cross-compile the binary on the host with
the host's caches and the integration Dockerfile could copy it in:

```sh
GOOS=linux GOARCH="$(docker info --format '{{.Architecture}}')" CGO_ENABLED=0 go build -o .build/agency ./cmd/agency
```

- Only `integration/Dockerfile.integration` should change. The production
  `Dockerfile` must stay self-contained, since operators build it directly.
- The binary embeds the documentation site, so the host must run the docs build
  (`mise run docs:build`) first, as `mise run build` does.
- Map Docker's architecture names (`x86_64`, `aarch64`) to `GOARCH` (`amd64`,
  `arm64`).
- Expected gain: the cold first build on a machine, for example on a fresh CI
  runner. Warm runs would save a second or two at most.

## Run the integration specs' agency commands without docker exec

Every `agency` command a spec runs is a `docker exec` into the Paseo container.
A run makes about 1,500 of them, at 55 ms each alone and about 115 ms with 14
parallel workers, so they account for roughly a quarter of all spec time. The
specs could run the `agency` CLI from the test process against a published Agency
port instead, keeping `docker exec` for what must run in the worker's
container, such as Git in the worktree.

## Other measured limits of the integration suite

- The Paseo mock provider's fastest model (`e2e-fast-stream`) streams every
  turn for a fixed 2 seconds.
- Restart specs boot a private Agency and Paseo pair, about 6 seconds each.
- A second Paseo daemon does not add capacity: two concurrent stacks ran 80
  specs in 80 seconds, the throughput of one stack.

## Smaller follow-ups

- Use the dispatch or handoff ID as the idempotency key when creating Paseo
  workspaces and agents, so the daemon itself rejects duplicate launches.
- Drop Node from the server image by rewriting the integration suite's fake
  `gh` (`integration/testdata/fake-gh`) without Node.
- `agency ticket claim` still runs `paseo status` to discover the host ID when
  `AGENCY_PASEO_HOST_ID` is unset. Replacing it needs Paseo's local daemon
  discovery (`PASEO_HOME`, local credentials, SSH targets) in the Go SDK.
