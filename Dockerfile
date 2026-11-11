FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /awf ./cmd/awf

FROM node:24-bookworm-slim
ARG PASEO_VERSION=0.15.4
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl gh && rm -rf /var/lib/apt/lists/*
RUN npm install -g "@getpaseo/cli@${PASEO_VERSION}"
COPY --from=build /awf /usr/local/bin/awf
ENTRYPOINT ["awf"]
ENV AWF_SERVER_ADDR=0.0.0.0:8080 AWF_SERVER_DB_PATH=/tmp/awf.db
CMD ["serve"]
