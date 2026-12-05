FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY caas-shared ./caas-shared
COPY caas-proxy ./caas-proxy
WORKDIR /src/caas-proxy
RUN CGO_ENABLED=0 go build -o /caas-proxy-bin .

FROM alpine:3.21
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
WORKDIR /app
COPY --from=builder /caas-proxy-bin /app/caas-proxy-bin
ENTRYPOINT ["/app/caas-proxy-bin"]
