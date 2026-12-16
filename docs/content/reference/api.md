---
title: HTTP API
weight: 4
---

The checked-in [OpenAPI contract](/openapi.yaml) is the source of truth for the Agency HTTP API. The [endpoint index](#endpoints), [operations](#operations) and [schemas](#schemas) below are generated from it whenever the documentation is built, so they always match the checked-in contract. Download the contract as [YAML](/openapi.yaml) or [JSON](/openapi.json) to generate a client.

## Authentication

All operations require an `Authorization: Bearer TOKEN` header. Issue an admin token with `agency token issue --name operator` using the server's signing key. Ordinary clients only need `AGENCY_TOKEN`. Admin scopes control project, ticket, worker, and approval operations; worker tokens are bound to a ticket and active session. Project-lead tokens are restricted to their project and lead session, with permissions for ticket management and collaboration but no configuration, approval, or stage-transition authority. See [Operations](/guides/operations.md).

## Example request

```sh
curl --fail-with-body "$AGENCY_SERVER/api/v1/board" \
  -H "Authorization: Bearer $AGENCY_TOKEN"
```

Most requests and responses use JSON. Attachment upload/download operations use the content types declared in the contract. Attachment downloads answer a single `Range` header (`bytes=0-1023`, `bytes=1024-` or `bytes=-512`) with `206 Partial Content` and a `Content-Range`, `416` for a range past the end, and the whole file for any other form; every answer has `Accept-Ranges: bytes` and an `ETag`. Stored `video/webm` and `video/mp4` attachments are served `inline` with a media-only content security policy; every other attachment is served as a download in a sandbox. The YAML Project document accepted by `agency apply` is converted to JSON for `PUT /api/v1/projects`.

## Errors and concurrency

Errors use `{"error":"message"}`. Typical statuses are `400` for invalid input, `401` for missing/invalid credentials, `403` for insufficient authority, `404` for an unknown resource, and `409` for a conflicting state. Each operation below lists its declared responses.

Ticket IDs are positive integers. State changes are checked by the server; an old stage assignment, stale approval, or concurrent launch may be rejected. A dispatch whose launch outcome is unconfirmed is reconciled by the server and refuses a new dispatch with `409` meanwhile; archiving the ticket abandons it. See [Run Agency in production](/guides/operations.md#dispatch-claim-and-clean-up).

## Tickets and the board

Ticket IDs are permanent positive integers that are never reused, and timestamps (`created_at`, `updated_at`) are UTC. Creation takes `project` and `workflow` together, or neither for an unassigned ticket. Titles are trimmed and must not be empty. Request bodies are limited to 1 MiB of JSON; attachments have their own limit.

`GET /api/v1/board` returns the applied projects sorted by name and the tickets sorted by descending ID, read in one transaction so the two agree. Empty collections are arrays, and every ticket carries its current workflow guidance. Archived tickets are included with `include_archived=true`.

## Endpoints

{{< api-reference endpoints >}}

## Operations

{{< api-reference operations >}}

## Schemas

{{< api-reference schemas >}}
