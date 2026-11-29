FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# The build context leaves out .git, so Go can't record the commit itself.
# Pass it as build arguments to have `agency version` report it, for example:
#   docker build --build-arg AGENCY_COMMIT="$(git rev-parse HEAD)" \
#     --build-arg AGENCY_DATE="$(git log -1 --format=%cI)" .
# Empty values keep the defaults: version "dev", commit and date "unknown".
ARG AGENCY_VERSION=dev
ARG AGENCY_COMMIT=
ARG AGENCY_DATE=
# The cache mounts keep compiled packages between builds, so a source change
# recompiles only what it touches instead of the whole binary.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build \
      -ldflags "-X agency/internal/version.Version=${AGENCY_VERSION:-dev} -X agency/internal/version.Commit=${AGENCY_COMMIT} -X agency/internal/version.Date=${AGENCY_DATE}" \
      -o /agency ./cmd/agency

# Keep this stage in step with Dockerfile.prebuilt, which the release images and
# the integration suite use with a prebuilt binary.
# Agency talks to the Paseo daemon over its WebSocket protocol and needs no
# Paseo CLI. Node stays because the integration suite mounts a Node fake gh.
FROM node:24-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl gh && rm -rf /var/lib/apt/lists/*
COPY --from=build /agency /usr/local/bin/agency
ENTRYPOINT ["agency"]
ENV AGENCY_SERVER_ADDR=0.0.0.0:8080 AGENCY_SERVER_DB_PATH=/tmp/agency.db
CMD ["serve"]
