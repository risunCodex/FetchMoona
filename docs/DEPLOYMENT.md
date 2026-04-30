# Fetchmoona Deployment Guide

## Prerequisites

- Go 1.21+ (for building from source)
- yt-dlp binary
- ffmpeg and ffprobe (for video merging)
- PostgreSQL 14+ (optional, for DB-backed API keys, route limits, usage tracking, and Telegram bot state)

## Quick Start

### 1. Install Dependencies

**Ubuntu/Debian:**
```bash
sudo apt update
sudo apt install -y ffmpeg
pip install -U yt-dlp
```

**macOS:**
```bash
brew install ffmpeg yt-dlp
```

**Windows:**
Download from:
- ffmpeg: https://ffmpeg.org/download.html
- yt-dlp: https://github.com/yt-dlp/yt-dlp/releases

### 2. Build

```bash
cd Fetchmoona
go build -o fetchmoona ./cmd/fetchmoona
```

### 3. Configure

```bash
cp .env.example .env
# Edit .env with your settings
```

### 4. Run

```bash
./fetchmoona
```

Server starts on `http://localhost:8080`

## Docker Deployment

### Dockerfile

```dockerfile
FROM golang:1.21-alpine AS builder

RUN apk add --no-cache git ffmpeg

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN go build -o fetchmoona ./cmd/fetchmoona

FROM alpine:latest

RUN apk add --no-cache ffmpeg python3 py3-pip ca-certificates
RUN pip3 install --no-cache-dir yt-dlp

WORKDIR /app
COPY --from=builder /app/fetchmoona .

ENV PORT=8080
EXPOSE 8080

CMD ["./fetchmoona"]
```

### Build and Run

```bash
docker build -t fetchmoona:latest .
docker run -d \
  -p 8080:8080 \
  -e WEB_SHARED_SECRET=0123456789abcdef0123456789abcdef \
  -e LOG_LEVEL=info \
  --name fetchmoona \
  fetchmoona:latest
```

## Railway Deployment

### railway.toml

```toml
[build]
builder = "NIXPACKS"

[deploy]
startCommand = "./fetchmoona"
restartPolicyType = "ON_FAILURE"
restartPolicyMaxRetries = 10
```

### Environment Variables

Set in Railway dashboard:
```
PORT=8080
LOG_LEVEL=info
LOG_FORMAT=json
YTDLP_BINARY=yt-dlp
WEB_SHARED_SECRET=<generate-random-secret>
DATABASE_URL=${{Postgres.DATABASE_URL}}  # optional for backend DB features; required when Telegram bot is enabled
```

### Deploy

```bash
railway up
```

## Production Checklist

### Security

- [ ] Change `WEB_SHARED_SECRET` to strong random value
- [ ] Configure `OUTBOUND_BLOCKED_CIDRS` to block private IPs
- [ ] Use HTTPS reverse proxy (nginx, Caddy, Cloudflare)
- [ ] Set `LOG_FORMAT=json` for structured logging

### Performance

- [ ] Tune rate limits based on expected traffic
- [ ] Configure `EXTRACT_CACHE_DIR` for persistent cache
- [ ] Adjust `OUTBOUND_MAX_CONNS_PER_HOST` for concurrency
- [ ] Set appropriate `MAX_DOWNLOAD_BYTES` limit
- [ ] Monitor memory usage and adjust `OUTBOUND_MAX_IDLE_CONNS`

### Monitoring

- [ ] Set up log aggregation (Loki, CloudWatch, etc.)
- [ ] Monitor `/health` endpoint
- [ ] Track rate limit 429 responses
- [ ] Monitor disk usage for artifacts/jobs
- [ ] Set up alerts for error rates

### Database

- [ ] Run backend core migrations before enabling DB-backed API keys or route limits
- [ ] Run bot tables if Telegram bot is enabled
- [ ] Create indexes on `events.created_at`
- [ ] Set up automated backups
- [ ] Configure connection pooling

## Reverse Proxy Setup

### Nginx

```nginx
upstream fetchmoona {
    server localhost:8080;
}

server {
    listen 443 ssl http2;
    server_name api.example.com;

    ssl_certificate /path/to/cert.pem;
    ssl_certificate_key /path/to/key.pem;

    client_max_body_size 1G;
    proxy_read_timeout 600s;

    location / {
        proxy_pass http://fetchmoona;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        
        # Disable buffering for streaming
        proxy_buffering off;
        proxy_request_buffering off;
    }
}
```

### Caddy

```
api.example.com {
    reverse_proxy localhost:8080 {
        flush_interval -1
    }
}
```

## Systemd Service

### /etc/systemd/system/fetchmoona.service

```ini
[Unit]
Description=Fetchmoona Media Service
After=network.target postgresql.service

[Service]
Type=simple
User=fetchmoona
WorkingDirectory=/opt/fetchmoona
EnvironmentFile=/opt/fetchmoona/.env
ExecStart=/opt/fetchmoona/fetchmoona
Restart=on-failure
RestartSec=5s

# Security
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/opt/fetchmoona/data

[Install]
WantedBy=multi-user.target
```

### Enable and Start

```bash
sudo systemctl daemon-reload
sudo systemctl enable fetchmoona
sudo systemctl start fetchmoona
sudo systemctl status fetchmoona
```

## Scaling

### Horizontal Scaling

Fetchmoona is stateless except for:
- Artifacts (use shared storage like S3)
- Jobs (use shared storage or Redis)
- Rate limiter (use Redis-backed implementation)

### Load Balancer Configuration

```
- Sticky sessions: Not required
- Health check: GET /health
- Timeout: 600s (for large downloads)
```

### Shared Storage

Replace local artifact/job storage with S3-compatible backend:

```bash
# Future: S3_BUCKET, S3_REGION, S3_ACCESS_KEY, S3_SECRET_KEY
```

## Troubleshooting

### High Memory Usage

- Reduce `OUTBOUND_MAX_IDLE_CONNS`
- Disable extraction cache: `EXTRACT_CACHE_DIR=`
- Lower `YTDLP_CONCURRENT_FRAGMENTS`

### Slow Downloads

- Increase `OUTBOUND_MAX_CONNS_PER_HOST`
- Check `OUTBOUND_RESPONSE_HEADER_TIMEOUT`
- Verify network bandwidth

### Rate Limit Issues

- Check whether `DATABASE_URL` points at a schema containing `public.api_keys` and `public.rate_limit_rules`
- Adjust DB rules in `public.rate_limit_rules` (via DownAria admin)
- Monitor 429 responses

### yt-dlp Errors

- Update yt-dlp: `pip install -U yt-dlp`
- Check `YTDLP_BINARY` path
- Verify platform support

## Maintenance

### Cleanup Old Artifacts

Artifacts auto-expire after `ARTIFACT_TTL`, but manual cleanup:

```bash
find /tmp/fetchmoona/artifacts -type f -mtime +1 -delete
```

### Update yt-dlp

```bash
pip install -U yt-dlp
sudo systemctl restart fetchmoona
```

### Database Maintenance

```sql
-- Clean old events (keep 30 days)
DELETE FROM public.events WHERE created_at < now() - interval '30 days';

-- Vacuum
VACUUM ANALYZE public.events;
VACUUM ANALYZE public.daily_stats;
```
