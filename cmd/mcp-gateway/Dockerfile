FROM golang:1.22-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY pkg/ ./pkg/
COPY cmd/mcp-gateway/ ./cmd/mcp-gateway/
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/mcp-gateway ./cmd/mcp-gateway

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/mcp-gateway /mcp-gateway
EXPOSE 8080
ENTRYPOINT ["/mcp-gateway"]
