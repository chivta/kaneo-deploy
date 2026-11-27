FROM golang:1.27-alpine AS dev
RUN go install github.com/air-verse/air@v1.67.4
WORKDIR /app
CMD ["air", "-c", ".air.toml"]

FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /relay ./cmd/relay

FROM alpine:3.24 AS production
RUN apk add --no-cache ca-certificates wget \
    && mkdir -p /app/data \
    && chown 10001:10001 /app/data
COPY --from=builder /relay /app/relay
USER 10001:10001
WORKDIR /app
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/health || exit 1
ENTRYPOINT ["/app/relay"]
