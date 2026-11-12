# Quickstart

Start with a local server and a manual workflow. Add Paseo when you are ready to dispatch agents.

## Build AWF

From the repository root, with mise installed:

```sh
mise install
mise run board:install
mise run build
```

The executable is `bin/awf`. Examples below use this path; install it on your PATH to use `awf` anywhere.

## Start the server

Generate a signing key and run the server in one terminal:

```sh
export AWF_SIGNING_KEY="$(openssl rand -hex 32)"
./bin/awf serve
```

The default address is `http://127.0.0.1:8080`; the database is `awf.db` in the current directory. Save the signing key securely. In another terminal, load that same key from your secure storage, then issue a token:

```sh
# AWF_SIGNING_KEY must be the same value used by the running server.
export AWF_TOKEN="$(./bin/awf token issue --name operator)"
export AWF_SERVER=http://127.0.0.1:8080
```

Admin tokens last one year. Anyone with the signing key can issue tokens. The server does not load a `.env` file automatically. See [configuration](environment.md) for the complete settings.

## Apply a Project

Save this as `project.yaml`:

```yaml
apiVersion: awf/v1
kind: Project
metadata:
  project: hello
spec:
  repository: github.com/example/project
  workflows:
    task:
      stages:
        - name: implement
          prompt: Implement the task and record the result.
```

Replace the example repository with yours. It is required even for manual workflows. Apply it and create a ticket:

```sh
./bin/awf apply -f project.yaml
./bin/awf project show hello
./bin/awf ticket create --project hello --workflow task --title "First task"
```

Use the returned ticket ID in place of `1` below:

```sh
./bin/awf ticket transition 1  # backlog → implement
./bin/awf ticket instructions 1
# Do the work described in the stage prompt.
./bin/awf ticket transition 1  # implement → done
./bin/awf ticket show 1 -o json
```

This workflow has no agents or checks, so an operator can advance it manually. Applying the same document again returns `changed: false` when nothing changed.

## Dispatch an agent

Run a Paseo daemon (0.15.0 or later) with a registered Git project and a configured provider. The AWF server connects to the daemon at `AWF_SERVER_PASEO_HOST` and does not need the `paseo` CLI; the Paseo host needs `awf` on its PATH. Set `spec.repository` to your repository in `HOST/OWNER/NAME` form, for example `github.com/example/project`. AWF infers the Paseo key as `remote:` followed by that value. If Paseo uses a different key, set `spec.agentRuntime.paseo.projectKey` explicitly.

Copy the [agent workflow example](examples.md), replace its `spec.repository` with your repository, and apply it:

```sh
./bin/awf apply -f examples/awf-workflow.yaml
./bin/awf ticket create --project example-project --workflow feature --title "Build a feature"
./bin/awf ticket dispatch 2 --base main
```

Replace `2` with the new ticket ID. Dispatch creates a worktree and launches a worker; the worker enters the first stage. The command returns without waiting for completion. Use [the workflow guide](workflows.md) for checks, acceptance, and recovery.

When agents run on another machine or in containers, set `AWF_SERVER_ADVERTISED_URL` to the AWF URL reachable from those agents.

## Add a project lead

An optional [project lead](project-leads.md) can groom work with you, create and dispatch tickets, and answer workers. Apply a configuration with `spec.lead`, then start it explicitly with `awf project lead start PROJECT`. The lead uses the main checkout; dispatched workers keep their isolated worktrees.

## Open the board

Use `mise run local:install` to install the host CLI and `mise run local:board:install` for the board. Run the persistent server in Docker Compose. Enter the AWF URL and admin token in the board's connection settings. See [Operations](operations.md).

For an isolated Compose environment containing AWF, Paseo, and the board, follow [the development stack guide](../dev/README.md).
