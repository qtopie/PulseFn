FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
COPY pkg/ ./pkg/
COPY cmd/orchestration/ ./cmd/orchestration/
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/orchestration ./cmd/orchestration

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/orchestration /orchestration
EXPOSE 8080
ENTRYPOINT ["/orchestration"]
