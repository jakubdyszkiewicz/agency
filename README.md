# awf

A Go server and CLI for an agentic workflow board. The first increment supports
creating and permanently deleting tickets. The server owns SQLite; every CLI
ticket operation goes through HTTP.

## Run

```sh
go build -o bin/awf ./cmd/awf
./bin/awf serve --db awf.db
```

In another terminal:

```sh
./bin/awf ticket create --title "Build the first workflow" --description "Start small."
# {"id":1,"title":"Build the first workflow","description":"Start small.",...}
./bin/awf ticket delete 1
# Deleted ticket 1
```

The server defaults to `127.0.0.1:8080`. To connect to another server:

```sh
export AWF_SERVER=http://server-host:8080
./bin/awf ticket create --title "A remote ticket"
./bin/awf ticket delete 1
# Or override the environment for one command:
./bin/awf ticket delete --server http://server-host:8080 2
```

Flags go before positional arguments. Use `awf --help` or append `--help` to a
command for its options. Errors go to stderr and produce a nonzero exit code;
creation prints JSON to stdout, including the assigned ID.

Use `awf serve --addr 0.0.0.0:8080` to listen on all interfaces. This initial API
has no authentication or TLS; use it on a trusted network. Ctrl-C or SIGTERM
gracefully stops the server. The database file is created automatically in an
existing directory and persists across restarts.

## HTTP API

| Method | Path | Request | Success |
| --- | --- | --- | --- |
| POST | `/api/tickets` | `{"title":"Required","description":"Optional"}` | `201`, ticket JSON |
| DELETE | `/api/tickets/{id}` | No body | `204`, no body |

Tickets have a positive integer ID, title, description, and UTC `created_at` and
`updated_at` timestamps. Deleted IDs are never reused. Titles are trimmed and
must contain non-whitespace characters. Creation accepts at most 1 MiB of JSON.
Invalid input returns `400`; deleting an unknown ticket returns `404`. API errors
use `{"error":"message"}`. Deletion permanently removes the row.

## Development

Requires Go 1.26 or later. SQLite uses the pure Go `modernc.org/sqlite` driver,
so no C compiler or standalone SQLite installation is needed.

```sh
go test -race ./...
go vet ./...
```

Tests exercise CLI requests against an HTTP server with a real temporary SQLite
database, including persistence across restarts, deletion, and failure cases.

The original design notes and illustrative examples are in [docs/research](docs/research).
Projects, configurable workflows, worker ownership, history, and a web board are
future increments.
