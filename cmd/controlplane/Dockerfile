FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
COPY pkg/ ./pkg/
COPY cmd/controlplane/ ./cmd/controlplane/
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/controlplane ./cmd/controlplane

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/controlplane /controlplane
EXPOSE 8080
ENTRYPOINT ["/controlplane"]
