# syntax=docker/dockerfile:1
# Multi-stage build for the goldpricer CLI.
# Build stage uses a pinned Go 1.26 image (no "latest"); the final
# image is scratch containing only the compiled binary, keeping the
# deployment surface minimal. Build for multiple architectures with:
#   docker buildx build --platform linux/amd64,linux/arm64 -t goldpricer .
#
# The tool only performs local file I/O (no HTTP service), so no ports
# are exposed or mapped.

FROM golang:1.26-bookworm AS build
ARG TARGETARCH
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags="-s -w" -o /out/goldpricer ./cmd/goldpricer

FROM scratch
LABEL org.opencontainers.image.title="goldpricer" \
      org.opencontainers.image.description="Chain gold store daily repricing & inventory reconciliation CLI"
COPY --from=build /out/goldpricer /usr/local/bin/goldpricer
ENTRYPOINT ["/usr/local/bin/goldpricer"]
