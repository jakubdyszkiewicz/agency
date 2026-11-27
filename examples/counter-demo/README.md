# Counter demo

A tiny counter backed by `state.json` beside the script. It starts at zero;
view it or add one with:

```sh
./counter.mjs
./counter.mjs increment
```

The state file is Git-ignored. Each Git worktree has its own independent counter.
Node.js is the only dependency.

To use it with the repository's Compose development setup, start the services
and build the host CLI from the Agency repository root:

```sh
mise run dev:up
mise run build
export PATH="$PWD/bin:$PATH"
export AGENCY_SERVER=http://127.0.0.1:18080
```

Then apply the example from its own directory:

```sh
cd examples/counter-demo
agency apply -f agency.yaml
```

For dispatch, Paseo must know the Agency repository. From the repository root,
register it in the development daemon if it is not already registered:

```sh
mise run dev:paseo -- project create /src
```

The checked-in `spec.repository` is the upstream Agency repository, from which Agency
infers the Paseo project key. Forks or checkouts without that origin may have a
different key; add `agentRuntime.paseo.projectKey` with the key from
`$PASEO_HOME/projects/projects.json` inside `mise run dev:shell`. Agents work in
a new Git worktree of the Agency repository, so commit the example and any other
desired changes on the dispatch base branch before starting an agent. The
example's files are under `examples/counter-demo` in that worktree.

See [local Compose development](../../dev/README.md) for the full setup.
