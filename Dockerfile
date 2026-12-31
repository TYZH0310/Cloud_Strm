# syntax=docker/dockerfile:1.7
# Cloud STRM — one statically linked Go binary + embedded admin UI.
# The same Dockerfile builds each architecture independently; see
# .github/workflows/docker.yml for the three release images.

FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG TARGETVARIANT=
ARG VERSION=dev
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download
COPY . .

RUN set -eu; \
    if [ "$TARGETARCH" = "arm" ] && [ -n "$TARGETVARIANT" ]; then export GOARM="${TARGETVARIANT#v}"; fi; \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
      go build -trimpath -ldflags "-s -w -X cloudstrm/internal/app.Version=${VERSION}" -o /out/cloudstrm .

FROM alpine:3.21
LABEL org.opencontainers.image.title="Cloud STRM" \
      org.opencontainers.image.description="夸克TV 自动 STRM 与旁挂文件生成工具"

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 1000 -S cloudstrm \
    && adduser -u 1000 -G cloudstrm -S -H -s /sbin/nologin cloudstrm \
    && mkdir -p /config /strm \
    && chown -R cloudstrm:cloudstrm /config /strm

COPY --from=build /out/cloudstrm /app/cloudstrm

ENV CLOUDSTRM_ADDR=:8080 \
    CLOUDSTRM_DATA_DIR=/config \
    TZ=Asia/Shanghai

WORKDIR /app
USER cloudstrm
EXPOSE 8080
VOLUME ["/config"]

ENTRYPOINT ["/app/cloudstrm"]
