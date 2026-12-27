# Multi-stage build: web/dist is checked in and embedded via //go:embed,
# so no Node.js is needed to build the image.
FROM golang:1.26-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH

RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/wechat-notify ./cmd/server

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata

# Inside a container the loops must be reachable from the host / reverse proxy.
# Protect the Admin port with an outer SSO/Access layer or ADMIN_TOKEN.
ENV ADMIN_ADDR=0.0.0.0:9478 \
    WEBHOOK_ADDR=0.0.0.0:9479 \
    NOTIFY_DATA=/data \
    TZ=Asia/Shanghai

VOLUME ["/data"]
EXPOSE 9478 9479

COPY --from=builder /out/wechat-notify /usr/local/bin/wechat-notify

ENTRYPOINT ["/usr/local/bin/wechat-notify"]
