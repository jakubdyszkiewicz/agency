# API changes

Treat `openapi/openapi.yaml` as the source of truth for the server API. Start every API contract change by updating the OpenAPI spec, then run `mise run generate` to regenerate the Go server and client code and the board's TypeScript client. Include the generated changes alongside the spec and update the implementation and consumers to match. Do not edit generated files by hand.
