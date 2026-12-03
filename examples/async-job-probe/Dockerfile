FROM golang:1.22-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY examples/async-job-probe/ ./examples/async-job-probe/
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/async-job-probe ./examples/async-job-probe

FROM alpine:3.20
RUN apk add --no-cache bash git ca-certificates
COPY --from=builder /out/async-job-probe /usr/local/bin/async-job-probe
ENTRYPOINT ["/usr/local/bin/async-job-probe"]
