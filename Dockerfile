# syntax=docker/dockerfile:1.7
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS builder
WORKDIR /src

ARG TARGETOS=linux
ARG TARGETARCH
ARG APP_VERSION=vdev

# Copy source and resolve dependencies
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY main.go ./
COPY internal/ internal/
COPY web/ web/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
      -ldflags="-s -w -X api_monitor/internal/bootstrap.appVersion=${APP_VERSION}" \
      -o /app/api-monitor .

# ---- Runtime ----
FROM alpine:3.20
LABEL org.opencontainers.image.source="https://github.com/ZhantaoLi/api_monitor_go" \
      org.opencontainers.image.licenses="MIT"

RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /app/api-monitor /usr/local/bin/api-monitor

WORKDIR /app
EXPOSE 8081
CMD ["api-monitor"]
