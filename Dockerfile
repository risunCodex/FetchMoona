# ============================================================
# FetchMoona-go — Multi-stage Docker build
# ============================================================

# ============================================================
# FetchMoona-go — Multi-stage Docker build
# ============================================================
# Builds two binaries: fetchmoona (API server) and telegram-bot (dedicated
# Telegram runtime). Both share the same runtime dependencies (ffmpeg, yt-dlp,
# curl_cffi). Docker Compose runs each as a separate service with distinct
# entrypoints.

# --- Stage 1: Build Go binaries ---
FROM golang:1.24-bookworm AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -ldflags="-s -w" -o /fetchmoona ./cmd/fetchmoona && \
    go build -ldflags="-s -w" -o /telegram-bot ./cmd/telegram-bot

# --- Stage 2: Runtime ---
FROM debian:bookworm-slim

# Install runtime deps: ffmpeg, python3, pip, ca-certs, deno (for yt-dlp YouTube)
RUN apt-get update && apt-get install -y --no-install-recommends \
    ffmpeg \
    python3 \
    python3-pip \
    ca-certificates \
    curl \
    unzip \
    && rm -rf /var/lib/apt/lists/*

# Install deno (required by yt-dlp for YouTube signature decryption)
RUN curl -fsSL https://deno.land/install.sh | DENO_INSTALL=/usr/local sh

# Install yt-dlp (nightly for latest YouTube fixes) + curl_cffi (for browser impersonation)
RUN pip3 install --no-cache-dir --break-system-packages \
    "yt-dlp @ https://github.com/yt-dlp/yt-dlp-nightly-builds/releases/latest/download/yt-dlp.tar.gz" \
    "curl_cffi>=0.10,<0.15"

# Copy both binaries from builder
COPY --from=builder /fetchmoona /telegram-bot /usr/local/bin/

# Create non-root user
RUN useradd -m -s /bin/bash fetchmoona
USER fetchmoona
WORKDIR /home/fetchmoona

# Create workspace dirs
RUN mkdir -p /home/fetchmoona/data

# Environment defaults (override via docker-compose or .env)
ENV HOST=0.0.0.0 \
    PORT=8080 \
    DOWNLOAD_DIR=/home/fetchmoona/data \
    DOWNLOAD_CONCURRENCY=8 \
    MAX_CONCURRENT_DOWNLOADS=6 \
    RATE_LIMIT_RPM=120

EXPOSE 8080 8082

# Default entrypoint (fetchmoona API). Override to "telegram-bot" for the bot.
ENTRYPOINT ["fetchmoona"]
