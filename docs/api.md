# HTTP API / OpenAPI

The checked-in [OpenAPI contract](../openapi/openapi.yaml) is the source of truth for the Agency HTTP API. The documentation site builds an endpoint index and a local API explorer directly from this file.

## Contract and explorer

Every operation lives under `/api/v1/`. Open `/docs/` on a running server, or run `mise run docs:serve`, and choose **HTTP API / OpenAPI** to browse the full reference. On the site, [open the API explorer](api-reference.html) for all parameters, request bodies, response codes, and component schemas. Download [OpenAPI YAML](../openapi/openapi.yaml) or [OpenAPI JSON](openapi.json) from the built site.

The explorer is read only: request execution is disabled. It does not connect to a live Agency server or retain credentials. Use the CLI or your own HTTP client to make requests against your server.

## Authentication

All operations require an `Authorization: Bearer TOKEN` header. Issue an admin token with `agency token issue --name operator` using the server's signing key. Ordinary clients only need `AGENCY_TOKEN`. Admin scopes control project, ticket, worker, and approval operations; worker tokens are bound to a ticket and active session. Project-lead tokens are restricted to their project and lead session, with permissions for ticket management and collaboration but no configuration, approval, or stage-transition authority. See [Operations](operations.md).

## Example request

```sh
curl --fail-with-body "$AGENCY_SERVER/api/v1/board" \
  -H "Authorization: Bearer $AGENCY_TOKEN"
```

Most requests and responses use JSON. Attachment upload/download operations use the content types declared in the contract. The YAML Project document accepted by `agency apply` is converted to JSON for `PUT /api/v1/projects`.

## Errors and concurrency

Errors use `{"error":"message"}`. Typical statuses are `400` for invalid input, `401` for missing/invalid credentials, `403` for insufficient authority, `404` for an unknown resource, and `409` for a conflicting state. Consult each operation's declared responses in the explorer.

Ticket IDs are positive integers. State changes are checked by the server; an old stage assignment, stale approval, or concurrent launch may be rejected. A dispatch whose launch outcome is unconfirmed is reconciled by the server and refuses a new dispatch with `409` meanwhile; archiving the ticket abandons it. See [Workflow guide](workflows.md).
