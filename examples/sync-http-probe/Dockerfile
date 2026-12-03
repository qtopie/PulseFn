FROM golang:1.22-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY pkg/ ./pkg/
COPY examples/sync-http-probe/ ./examples/sync-http-probe/
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/sync-http-probe ./examples/sync-http-probe

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/sync-http-probe /sync-http-probe
EXPOSE 8080
ENTRYPOINT ["/sync-http-probe"]
