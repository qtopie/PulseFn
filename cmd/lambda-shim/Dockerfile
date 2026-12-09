FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/lambda-shim ./cmd/lambda-shim

FROM alpine:3.20
RUN adduser -D -u 65532 pulsefn
USER 65532:65532
COPY --from=builder /out/lambda-shim /usr/local/bin/lambda-shim
ENTRYPOINT ["/usr/local/bin/lambda-shim"]
