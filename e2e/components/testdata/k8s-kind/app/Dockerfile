FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY main.go .
RUN CGO_ENABLED=0 go build -o /out/e2e-app main.go

FROM alpine:3.21
RUN apk add --no-cache curl
COPY --from=builder /out/e2e-app /usr/local/bin/e2e-app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/e2e-app"]
