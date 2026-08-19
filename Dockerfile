# ============================================================
# FetchMoona-go — Reproducible & Verifiable Multi-stage Docker build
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

# Pinned runtime tool versions and checksums
ARG DENO_VERSION=v2.2.3
ARG DENO_SHA256=1e1b21ba370ea8ea46ce78d8a7c2b3e5cb6e952674e2d33451fc70a1a0cfc4eb
ARG YTDLP_VERSION=2025.02.19
ARG CURL_CFFI_VERSION=0.13.0

# Install runtime dependencies
RUN apt-get update && apt-get install -y --no-install-recommends \
    ffmpeg \
    python3 \
    python3-pip \
    ca-certificates \
    curl \
    unzip \
    && rm -rf /var/lib/apt/lists/*

# Install checksum-verified Deno binary
RUN curl -fsSL "https://github.com/denoland/deno/releases/download/${DENO_VERSION}/deno-x86_64-unknown-linux-gnu.zip" -o /tmp/deno.zip \
    && echo "${DENO_SHA256}  /tmp/deno.zip" | sha256sum -c - \
    && unzip -q /tmp/deno.zip -d /usr/local/bin \
    && rm /tmp/deno.zip \
    && chmod +x /usr/local/bin/deno

# Install pinned Python dependencies
RUN pip3 install --no-cache-dir --break-system-packages \
    "yt-dlp==${YTDLP_VERSION}" \
    "curl_cffi==${CURL_CFFI_VERSION}"

# Copy binary from builder stage
COPY --from=builder /fetchmoona /usr/local/bin/

# Create non-root user
RUN useradd -m -s /bin/bash fetchmoona
USER fetchmoona
WORKDIR /home/fetchmoona

# Create confined workspace dirs
RUN mkdir -p /home/fetchmoona/data

# Environment defaults
ENV HOST=0.0.0.0 \
    PORT=8080 \
    DOWNLOAD_DIR=/home/fetchmoona/data \
    DOWNLOAD_CONCURRENCY=8 \
    MAX_CONCURRENT_DOWNLOADS=6 \
    RATE_LIMIT_RPM=120

EXPOSE 8080

# Container readiness healthcheck
HEALTHCHECK --interval=15s --timeout=5s --start-period=5s --retries=3 \
    CMD curl -f http://127.0.0.1:8080/health/ready || exit 1

ENTRYPOINT ["fetchmoona"]
