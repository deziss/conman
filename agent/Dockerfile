# Build stage
FROM golang:1.24-alpine AS builder

WORKDIR /app

# Version stamped into the binary (buildinfo.Version)
ARG VERSION=dev

# Install git for go mod
RUN apk add --no-cache git ca-certificates

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy source
COPY . .

# Build with optimizations
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w -X conman-agent/internal/buildinfo.Version=${VERSION}" -o conman-agent ./cmd/agent

# Final stage - minimal image with shell
FROM alpine:latest

# Install dependencies for shell and network tools, Docker CLI/Compose, and git.
# go-git handles http(s)/ssh entirely in Go, but its file:// transport drives the
# real `git upload-pack`/`receive-pack`, so importing from or pushing to a
# repository on the host needs the binary - exactly as compose needs docker-cli.
RUN apk add --no-cache ca-certificates curl bash iproute2 docker-cli docker-cli-compose git

# BuildKit client, for the containerd build-cache actions. Plain containerd has
# no build cache of its own: it belongs to buildkitd, which the agent reaches
# over the host daemon's socket. The upstream release binary is statically
# linked, so it runs on musl. Pinned because the agent parses buildctl's output.
ARG BUILDKIT_VERSION=v0.35.2
# Defaults to the build platform's architecture when the image is built without
# buildx; buildx sets it automatically.
ARG TARGETARCH=amd64
RUN curl -fsSL -o /tmp/buildkit.tgz \
      "https://github.com/moby/buildkit/releases/download/${BUILDKIT_VERSION}/buildkit-${BUILDKIT_VERSION}.linux-${TARGETARCH}.tar.gz" \
    && tar -xzf /tmp/buildkit.tgz -C /usr/local bin/buildctl \
    && rm -f /tmp/buildkit.tgz \
    && chmod 0755 /usr/local/bin/buildctl \
    && buildctl --version

# Copy the binary

# Copy the binary
COPY --from=builder /app/conman-agent /conman-agent

# Expose scrape port
EXPOSE 5073

# Run the agent
ENTRYPOINT ["/conman-agent"]
