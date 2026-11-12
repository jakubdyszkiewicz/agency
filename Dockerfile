FROM node:24-bookworm-slim AS docs
WORKDIR /src
COPY docs/package.json docs/package-lock.json docs/
RUN cd docs && npm ci
COPY docs docs
COPY openapi openapi
COPY examples examples
COPY dev/README.md dev/
COPY e2e/README.md e2e/
COPY plugins/paseo-awf-board/e2e/README.md plugins/paseo-awf-board/e2e/
RUN node docs/site/build.mjs && node docs/site/check.mjs

FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=docs /src/internal/docsite/dist internal/docsite/dist
# The cache mounts keep compiled packages between builds, so a source change
# recompiles only what it touches instead of the whole binary.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /awf ./cmd/awf

FROM node:24-bookworm-slim
ARG PASEO_VERSION=0.15.4
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl gh && rm -rf /var/lib/apt/lists/*
RUN npm install -g "@getpaseo/cli@${PASEO_VERSION}"
COPY --from=build /awf /usr/local/bin/awf
ENTRYPOINT ["awf"]
ENV AWF_SERVER_ADDR=0.0.0.0:8080 AWF_SERVER_DB_PATH=/tmp/awf.db
CMD ["serve"]
