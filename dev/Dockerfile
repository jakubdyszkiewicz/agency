FROM golang:1.26 AS go
FROM node:24-bookworm
ARG PASEO_VERSION=0.18.1
ARG CODEX_VERSION=0.167.0
ARG OPENCODE_VERSION=1.19.5
ARG MISE_VERSION=2026.11.1
RUN apt-get update && apt-get install -y --no-install-recommends git tini ca-certificates curl gh && rm -rf /var/lib/apt/lists/*
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH
RUN npm install -g "@getpaseo/cli@${PASEO_VERSION}" "@openai/codex@${CODEX_VERSION}" "opencode-ai@${OPENCODE_VERSION}"
RUN curl -fsSL https://mise.run | MISE_VERSION="v${MISE_VERSION}" MISE_INSTALL_PATH=/usr/local/bin/mise sh
COPY dev/agency /usr/local/bin/agency
COPY dev/health.mjs dev/demo.mjs dev/seed.mjs /opt/agency-dev/
RUN chmod 711 /root
WORKDIR /src
ENTRYPOINT ["/usr/bin/tini", "-g", "--"]
