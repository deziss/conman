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

# Copy the binary

# Copy the binary
COPY --from=builder /app/conman-agent /conman-agent

# Expose scrape port
EXPOSE 5073

# Run the agent
ENTRYPOINT ["/conman-agent"]
