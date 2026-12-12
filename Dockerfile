# syntax=docker/dockerfile:1

# ---- build stage -------------------------------------------------------------
# $BUILDPLATFORM = the machine running the build (e.g. arm64 Mac). Go cross-
# compiles natively, so multi-arch images build fast without QEMU emulation.
ARG GO_VERSION=1.27
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build

WORKDIR /src

# Download modules first, in their own layer: it is cached until go.mod/go.sum change.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
# CGO_ENABLED=0 -> fully static binary, runs on distroless/static (no libc).
# -trimpath removes local paths; -s -w strips debug info (smaller image).
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/my-utils ./cmd/my-utils

# ---- runtime stage -----------------------------------------------------------
# distroless/static: no shell, no package manager, CA certs + tzdata only.
# :nonroot runs as UID 65532. Tiny attack surface; the image is a few MB.
FROM gcr.io/distroless/static-debian12:nonroot

ARG VERSION=dev
LABEL org.opencontainers.image.title="my-utils MCP server" \
      org.opencontainers.image.description="MCP server with developer utility tools (Go)" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="MIT"

COPY --from=build /out/my-utils /my-utils

# In a container the server speaks HTTP and must listen on all interfaces.
# Override with -e MCP_TRANSPORT=stdio for `docker run -i` stdio usage.
# Metrics live on their own port so the MCP ingress never exposes them.
ENV MCP_TRANSPORT=http \
    MCP_ADDR=:8080 \
    MCP_METRICS_ADDR=:9090

EXPOSE 8080 9090
USER nonroot:nonroot
ENTRYPOINT ["/my-utils"]
