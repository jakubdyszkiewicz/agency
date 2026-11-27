# The documentation site is built with Hugo; its theme is a Hugo module, which
# Hugo fetches with Go.
FROM golang:1.26 AS docs
ARG TARGETARCH
ARG HUGO_VERSION=0.170.1
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) sum=841a5462853aefc9942e4de1e8a5d75584b6a5181941e6ad3f1d745190e03cd8 ;; \
      arm64) sum=6f57f13bc47c000c0d36c7f5a446d6c06f7956d8e102cc2a13735e0c0225b2d2 ;; \
      *) echo "unsupported architecture $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    file="hugo_extended_${HUGO_VERSION}_linux-${TARGETARCH}.tar.gz"; \
    curl -fsSLo "/tmp/$file" "https://github.com/gohugoio/hugo/releases/download/v${HUGO_VERSION}/$file"; \
    echo "$sum  /tmp/$file" | sha256sum -c -; \
    tar -xzf "/tmp/$file" -C /usr/local/bin hugo; \
    rm "/tmp/$file"
WORKDIR /src
COPY docs docs
COPY openapi openapi
COPY examples examples
RUN --mount=type=cache,target=/root/.cache/hugo_cache \
    hugo --source docs --destination /src/internal/docsite/dist --baseURL /docs/ --minify --gc --panicOnWarning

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
