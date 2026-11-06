FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /awf ./cmd/awf

FROM alpine:3.22
COPY --from=build /awf /usr/local/bin/awf
ENTRYPOINT ["awf"]
ENV AWF_SERVER_ADDR=0.0.0.0:8080 AWF_SERVER_DB_PATH=/tmp/awf.db
CMD ["serve"]
