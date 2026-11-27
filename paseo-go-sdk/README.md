# Go Paseo SDK

`github.com/jakubdyszkiewicz/paseo-go-sdk` is a Go client for the
[Paseo](https://www.npmjs.com/package/@getpaseo/cli) daemon. It speaks the
daemon's WebSocket protocol directly, so an operation costs a round trip of a
millisecond or two instead of starting the Node.js `paseo` CLI (about half a
second and half a CPU-second per call). Agency's server uses it for every Paseo
operation, and the integration specs use it to prepare and inspect the daemon.

The module lives in this repository as `paseo-go-sdk/` with its own `go.mod`
and no dependency on Agency, so it can move to its own repository unchanged. Agency
depends on it through a `replace` directive in its `go.mod`.

## Usage

```go
c, err := paseo.Dial(ctx, paseo.Options{Endpoint: "127.0.0.1:6767", Password: password})
if err != nil {
	return err
}
defer c.Close()
fmt.Println("daemon", c.ServerID())

var req protocol.AgentCreateRequest
req.Config.Provider, req.Config.Cwd = "claude", "/path/to/workspace"
req.WorkspaceId = paseo.Ptr(workspaceID)
req.Labels = paseo.Ptr(map[string]string{"team": "docs"})
req.InitialPrompt = paseo.Ptr("Summarize the open issues.")
agent, err := c.CreateAgent(ctx, req)
```

`Endpoint` accepts what the CLI's `--host` accepts for direct connections: a
port, `host:port`, `tcp://host:port`, a `ws://` or `wss://` URL (a password may
come in the user info or `?password=`; `?ssl=true` selects `wss`), or a Unix
socket as `unix:///path`, `/path` or `~/path`. It does not discover a local
daemon through `PASEO_HOME`, SSH targets or pairing offers.

A `Client` is one connection. Its methods are safe for concurrent use; the
client matches responses to requests by request ID. When the connection fails,
pending and later calls return an error; dial again to reconnect.

| Method | Daemon message | CLI equivalent |
| --- | --- | --- |
| `Dial`, `ServerID` | `hello`, `server_info` | `paseo status` (server ID) |
| `ListProjects`, `AddProject`, `RemoveProject` | `project.list`, `project.add`, `project.remove` | `paseo project ls/create/delete` |
| `ListWorkspaces` | `fetch_workspaces_request` | `paseo workspace ls [--background]` |
| `CreateWorkspace` with `DirectorySource` or `WorktreeSource` | `workspace.create.request` | `paseo workspace create` |
| `ArchiveWorkspace` | `archive_workspace_request` | `paseo workspace archive` |
| `FetchAgent` | `fetch_agent_request` | `paseo inspect` |
| `ListAgents` | `fetch_agents_request` | `paseo ls --global [--label]` |
| `CreateAgent` | `agent.create.request` | `paseo run --no-wait` |
| `SendAgentMessage` | `send_agent_message_request` | `paseo send --no-wait` |
| `CancelAgent`, `ArchiveAgent` | `cancel_agent_request`, `archive_agent_request` | `paseo stop`, `paseo archive` |
| `FetchAgentTimeline` | `fetch_agent_timeline_request` | `paseo logs` |
| `CreateTerminal`, `SendTerminalInput`, `CaptureTerminal`, `KillTerminal` | terminal messages | `paseo terminal create/send-keys/capture/kill` |

`Call` and `Notify` send any other session message. Errors the daemon reports
come back as `*RPCError`, a refused hello as `*HelloRejectedError`, and a
missing agent as `ErrNotFound`. `CreateWorkspace` and `CreateAgent` fill in a
random idempotency key unless the request has one; pass a stable key to make
retries safe.

## Protocol types

The `protocol` package holds Go types for each message, generated from the Zod
schemas Paseo publishes in `@getpaseo/protocol`:

1. `protocol/schema/export/export.mjs` exports the messages the SDK uses, and
   the payloads they share, as OpenAPI components in
   `protocol/schema/protocol.json`. The export uses each schema's Zod input,
   which is the JSON on the wire: fields with defaults are optional.
2. `oapi-codegen` turns that document into `protocol/protocol.gen.go`.

Both outputs are committed. To change the Paseo version, set it in
`protocol/schema/export/package.json` and update the lock file. To use another
message, add it to the list in `export.mjs`. Then run:

```sh
mise run paseo:schema    # export protocol/schema/protocol.json
mise run api:generate    # regenerate protocol/protocol.gen.go
```

Generation can fail on colliding Go type names; name one of them in the
`goTypeNames` table in `export.mjs`.

## Testing

`paseotest` runs an in-process fake daemon for unit tests. It answers the hello
with `server_info`, records every request, and replies with whatever a test's
handler returns; requests without a handler get an `rpc_error`:

```go
daemon := paseotest.New(t)
daemon.ServerID = "host"
daemon.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response",
	map[string]any{"agent": map[string]any{"id": "a1", "cwd": "/w", "provider": "mock", "status": "idle"}}))
c, err := paseo.Dial(ctx, paseo.Options{Endpoint: daemon.Endpoint()})
```

`go test ./...` in `paseo-go-sdk/` runs the SDK's unit tests; `mise run go:test`
runs them with Agency's. `TestLiveDaemon` drives every operation against a real,
disposable daemon with the mock provider and a registered Git project at
`/test/project`. It runs only when `PASEO_SDK_TEST_ENDPOINT` names the daemon:

```sh
PASEO_SDK_TEST_ENDPOINT=127.0.0.1:6767 go test -run TestLiveDaemon .
```
