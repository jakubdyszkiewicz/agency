FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /awf ./cmd/awf

FROM node:24-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends git tini ca-certificates && rm -rf /var/lib/apt/lists/*
ARG PASEO_VERSION=0.14.0
RUN npm install -g "@getpaseo/cli@${PASEO_VERSION}"
COPY plugins/paseo-awf-board/package.json plugins/paseo-awf-board/package-lock.json /opt/awf-board/
RUN cd /opt/awf-board && npm ci
COPY plugins/paseo-awf-board/ /opt/awf-board/
COPY --from=build /awf /usr/local/bin/awf
COPY integration/runtime.mjs /opt/awf-test/runtime.mjs
ENV HOME=/test/home PASEO_HOME=/test/paseo XDG_CACHE_HOME=/test/cache \
    AWF_SERVER=http://127.0.0.1:8080 AWF_SERVER_PASEO_HOST=127.0.0.1:6767 \
    AWF_SERVER_ADVERTISED_URL=http://127.0.0.1:8080 PASEO_LISTEN=0.0.0.0:6767 \
    PASEO_RELAY_ENABLED=0 PASEO_WEB_UI_ENABLED=true \
    PASEO_DICTATION_ENABLED=false PASEO_VOICE_MODE_ENABLED=false \
    PASEO_SERVICE_PROXY_ENABLED=false NODE_ENV=development PASEO_NODE_ENV=development
WORKDIR /test
ENTRYPOINT ["/usr/bin/tini", "-g", "--", "node", "/opt/awf-test/runtime.mjs"]
