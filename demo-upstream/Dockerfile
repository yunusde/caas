FROM golang:1.24-alpine AS builder
WORKDIR /src/demo-upstream
COPY go.mod ./
COPY . ./
RUN CGO_ENABLED=0 go build -o /demo-upstream-bin .

FROM alpine:3.21
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
WORKDIR /app
COPY --from=builder /demo-upstream-bin /app/demo-upstream-bin
EXPOSE 3000
ENTRYPOINT ["/app/demo-upstream-bin"]
