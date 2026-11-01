FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /awf ./cmd/awf

FROM alpine:3.22
COPY --from=build /awf /usr/local/bin/awf
ENTRYPOINT ["awf"]
CMD ["serve", "--addr", "0.0.0.0:8080", "--db", "/tmp/awf.db"]
