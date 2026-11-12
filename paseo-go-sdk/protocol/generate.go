// Package protocol holds Go types for the Paseo daemon WebSocket protocol,
// generated from the Zod schemas in @getpaseo/protocol. schema/protocol.json is
// the exported snapshot; regenerate both with `mise run paseo:schema` followed
// by `mise run api:generate` after changing the Paseo version or message list.
package protocol

//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.6.0 -config oapi-codegen.yaml schema/protocol.json
