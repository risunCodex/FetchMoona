# Self-Hosted VPS Deployment

FetchMoona-go v3 running on VPS with Cloudflare Tunnel (HTTPS).


cd /opt/fetchmoona

## Server Info

| Item | Value |
|------|-------|
| VPS IP | `187.77.116.8` |
| OS | Ubuntu/Debian |
| Container | Docker (`fetchmoona`) |
| Port | 8080 (internal) |
| Tunnel URL | `https://request-ate-efficiently-learn.trycloudflare.com` |
| Project path | `/opt/fetchmoona` |
| Branch | `rebase` |

## Endpoints

```
Health:    GET    https://request-ate-efficiently-learn.trycloudflare.com/health
OpenAPI:   GET    https://request-ate-efficiently-learn.trycloudflare.com/api/v1/openapi.json
Extract:   POST   https://request-ate-efficiently-learn.trycloudflare.com/api/v1/extract
Download:  POST   https://request-ate-efficiently-learn.trycloudflare.com/api/v1/download
Status:    GET    https://request-ate-efficiently-learn.trycloudflare.com/api/v1/download/{id}
File:      GET    https://request-ate-efficiently-learn.trycloudflare.com/api/v1/download/{id}/file
Cancel:    DELETE https://request-ate-efficiently-learn.trycloudflare.com/api/v1/download/{id}
Merge:     POST   https://request-ate-efficiently-learn.trycloudflare.com/api/v1/merge
Convert:   POST   https://request-ate-efficiently-learn.trycloudflare.com/api/v1/convert
Cookies:   POST   https://request-ate-efficiently-learn.trycloudflare.com/api/v1/cookies (internal)
```

## Quick Commands (VPS)

```bash
# SSH in
ssh root@187.77.116.8

# Logs
cd /opt/fetchmoona && docker compose logs -f

# Restart container
docker compose restart

# Update code + rebuild
git pull && docker compose up -d --build

# Cloudflare tunnel (check URL)
cat /tmp/cloudflared.log | grep trycloudflare

# Restart tunnel (URL will change!)
pkill cloudflared
nohup cloudflared tunnel --url http://localhost:8080 > /tmp/cloudflared.log 2>&1 &
sleep 3 && grep -o 'https://.*trycloudflare.com' /tmp/cloudflared.log

# Stop everything
docker compose down
pkill cloudflared
```

## Deploy from Local

```powershell
# Option A: deploy.sh (from Git Bash / WSL)
./deploy.sh root@187.77.116.8

# Option B: manual push + pull
git push  # from local
# then on VPS:
ssh root@187.77.116.8 "cd /opt/fetchmoona && git pull && docker compose up -d --build"
```

## Test from Local (PowerShell)

```powershell
$base = "https://request-ate-efficiently-learn.trycloudflare.com"

# Health
Invoke-RestMethod "$base/health"

# Extract TikTok
Invoke-RestMethod -Uri "$base/api/v1/extract" -Method POST -ContentType "application/json" -Body '{"url":"https://www.tiktok.com/@khaborofficial/video/7510093618498697478"}'

# Extract YouTube
Invoke-RestMethod -Uri "$base/api/v1/extract" -Method POST -ContentType "application/json" -Body '{"url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ"}'

# Full fetch (extract + download)
.\scripts\fetch.ps1 "https://vt.tiktok.com/ZSxQSEubN/" -Server $base
```

## Notes

- Tunnel URL **changes** setiap restart `cloudflared` (karena pakai quick tunnel, bukan custom domain)
- Kalau mau permanent URL, perlu Cloudflare account + `cloudflared tunnel login` + custom domain
- `INTERNAL_API_KEY` protect cookie endpoints — set di `/opt/fetchmoona/.env`
- Downloaded files ada di Docker volume `fetchmoona_downloads` (mapped to `/home/fetchmoona/data/`)
- Rate limit: 120 req/min per IP
