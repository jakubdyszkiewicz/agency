---
title: Getting started
weight: 1
---

Start with a local server and a manual workflow. Add Paseo when you are ready to dispatch agents.

## Build Agency

From the repository root, with mise installed:

```sh
mise install
mise run ui:install
mise run build
```

The executable is `bin/agency`. Examples below use this path; install it on your PATH to use `agency` anywhere.

## Start the server

Generate a signing key and run the server in one terminal:

```sh
export AGENCY_SIGNING_KEY="$(openssl rand -hex 32)"
./bin/agency serve
```

The default address is `http://127.0.0.1:8080`; the database is `agency.db` in the current directory. Save the signing key securely. In another terminal, load that same key from your secure storage, then issue a token:

```sh
# AGENCY_SIGNING_KEY must be the same value used by the running server.
export AGENCY_TOKEN="$(./bin/agency token issue --name operator)"
export AGENCY_SERVER=http://127.0.0.1:8080
```

Admin tokens last one year. Anyone with the signing key can issue tokens. The server does not load a `.env` file automatically. See [configuration](/reference/environment.md) for the complete settings.

## Apply a Project

Save this as `project.yaml`:

```yaml
apiVersion: agency/v1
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
./bin/agency apply -f project.yaml
./bin/agency project show hello
./bin/agency ticket create --project hello --workflow task --title "First task"
```

Use the returned ticket ID in place of `1` below:

```sh
./bin/agency ticket transition 1  # backlog → implement
./bin/agency ticket instructions 1
# Do the work described in the stage prompt.
./bin/agency ticket transition 1  # implement → done
./bin/agency ticket show 1 -o json
```

This workflow has no agents or checks, so an operator can advance it manually. Applying the same document again returns `changed: false` when nothing changed.

## Dispatch an agent

Run a Paseo daemon (0.15.0 or later) with a registered Git project and a configured provider. The Agency server connects to the daemon at `AGENCY_SERVER_PASEO_HOST` and does not need the `paseo` CLI; the Paseo host needs `agency` on its PATH. Set `spec.repository` to your repository in `HOST/OWNER/NAME` form, for example `github.com/example/project`. Agency infers the Paseo key as `remote:` followed by that value. If Paseo uses a different key, set `spec.agentRuntime.paseo.projectKey` explicitly. The repository you dispatch into does not need to contain Agency.

Copy the [agent workflow example](/guides/examples.md), replace its `spec.repository` with your repository, and apply it:

```sh
./bin/agency apply -f examples/agency-workflow.yaml
./bin/agency ticket create --project example-project --workflow feature --title "Build a feature"
./bin/agency ticket dispatch 2 --base main
```

Replace `2` with the new ticket ID. Dispatch creates a worktree and launches a worker; the worker enters the first stage. The command returns without waiting for completion. Use [the workflow guide](/guides/workflows.md) for checks, acceptance, and recovery.

When agents run on another machine or in containers, set `AGENCY_SERVER_ADVERTISED_URL` to the Agency URL reachable from those agents.

## Add a project lead

An optional [project lead](/guides/project-leads.md) can groom work with you, create and dispatch tickets, and answer workers. Apply a configuration with `spec.lead`, then start it explicitly with `agency project lead start PROJECT`. The lead uses the main checkout; dispatched workers keep their isolated worktrees.

## Open the Agency UI

Use `mise run local:install` to install the host CLI and `mise run local:ui:install` for the Agency UI. Run the persistent server in Docker Compose. Enter the Agency URL and admin token in the Agency UI connection settings. See [Operations](/guides/operations.md).

For an isolated Compose environment containing Agency, Paseo, and the Agency UI, follow [the development stack guide](/contributing/dev-stack.md).
