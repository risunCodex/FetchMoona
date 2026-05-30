# ============================================================
# FetchMoona-go — Multi-stage Docker build
# ============================================================

# --- Stage 1: Build Go binary ---
FROM golang:1.24-bookworm AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -ldflags="-s -w" -o /fetchmoona ./cmd/fetchmoona

# --- Stage 2: Runtime ---
FROM debian:bookworm-slim

# Install runtime deps: ffmpeg, python3, pip, ca-certs
RUN apt-get update && apt-get install -y --no-install-recommends \
    ffmpeg \
    python3 \
    python3-pip \
    ca-certificates \
    curl \
    && rm -rf /var/lib/apt/lists/*

# Install yt-dlp + curl_cffi (for browser impersonation)
RUN pip3 install --no-cache-dir --break-system-packages \
    "yt-dlp>=2025.01" \
    "curl_cffi>=0.10,<0.15"

# Copy binary from builder
COPY --from=builder /fetchmoona /usr/local/bin/fetchmoona

# Create non-root user
RUN useradd -m -s /bin/bash fetchmoona
USER fetchmoona
WORKDIR /home/fetchmoona

# Create workspace dirs
RUN mkdir -p /home/fetchmoona/downloads /home/fetchmoona/workspace

# Environment defaults (override via docker-compose or .env)
ENV HOST=0.0.0.0 \
    PORT=8080 \
    DOWNLOAD_DIR=/home/fetchmoona/downloads \
    DOWNLOAD_CONCURRENCY=8 \
    MAX_CONCURRENT_DOWNLOADS=6 \
    RATE_LIMIT_RPM=120

EXPOSE 8080

ENTRYPOINT ["fetchmoona"]
