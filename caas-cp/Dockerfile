FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY caas-shared ./caas-shared
COPY caas-cp ./caas-cp
WORKDIR /src/caas-cp
RUN CGO_ENABLED=0 go build -o /caas-cp-bin .

FROM alpine:3.21
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
RUN mkdir -p /data
WORKDIR /app
COPY --from=builder /caas-cp-bin /app/caas-cp-bin
EXPOSE 8085
ENTRYPOINT ["/app/caas-cp-bin"]
