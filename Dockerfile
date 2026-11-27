FROM node:24-bookworm-slim AS docs
WORKDIR /src
COPY docs/package.json docs/package-lock.json docs/
RUN cd docs && npm ci
COPY docs docs
COPY openapi openapi
COPY examples examples
COPY dev/README.md dev/
COPY e2e/README.md e2e/
COPY paseo-go-sdk/README.md paseo-go-sdk/
COPY IDEAS.md ./
COPY plugins/paseo-agency-ui/e2e/README.md plugins/paseo-agency-ui/e2e/
RUN node docs/site/build.mjs && node docs/site/check.mjs

FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
# go.mod replaces the Paseo SDK with this local module.
COPY paseo-go-sdk/go.mod paseo-go-sdk/go.sum paseo-go-sdk/
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=docs /src/internal/docsite/dist internal/docsite/dist
# The cache mounts keep compiled packages between builds, so a source change
# recompiles only what it touches instead of the whole binary.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /agency ./cmd/agency

# Agency talks to the Paseo daemon over its WebSocket protocol and needs no
# Paseo CLI. Node stays because the integration suite mounts a Node fake gh.
FROM node:24-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl gh && rm -rf /var/lib/apt/lists/*
COPY --from=build /agency /usr/local/bin/agency
ENTRYPOINT ["agency"]
# The default database, agency.db, lands in /tmp. The image sets no
# AGENCY_SERVER_DB_PATH, so a deployment's legacy AWF_SERVER_DB_PATH applies.
WORKDIR /tmp
ENV AGENCY_SERVER_ADDR=0.0.0.0:8080
CMD ["serve"]
