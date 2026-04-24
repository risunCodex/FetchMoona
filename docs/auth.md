# Authentication

Fetchmoona supports JWT authentication for DownAria web integration and optional API key authentication for protected `/api/v1/*` deployments.

## Overview

| Endpoint | Auth Required | Use Case |
|----------|---------------|----------|
| `/api/v1/*` | No by default, API key when configured | Public API and optional protected API mode |
| `/api/web/session` | Yes (`X-Web-Key`) | JWT bootstrap for DownAria server |
| `/api/web/*` | Yes (JWT) | DownAria frontend integration |
| `/health` | No | Service health check |

## JWT Authentication

### Session Creation

**Request:**
```bash
POST /api/web/session
Content-Type: application/json
X-Web-Key: <shared-web-secret>

{
  "client_id": "downaria-web"
}
```

**Response:**
```json
{
  "success": true,
  "data": {
    "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...",
    "expires_in": 3600
  }
}
```

### Using Token

**Option 1: Authorization Header**
```bash
curl -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://x.com/user/status/123"}' \
  http://localhost:8080/api/web/extract
```

**Option 2: Cookie**
```bash
curl -b "session=<token>" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://x.com/user/status/123"}' \
  http://localhost:8080/api/web/extract
```

### Token Claims

```json
{
  "iss": "fetchmoona",
  "aud": ["downaria-web"],
  "sub": "web-session",
  "exp": 1704070800,
  "iat": 1704067200
}
```

### Security Features

- **HS256 signing**: Symmetric key signature
- **Bootstrap secret**: Only DownAria server can mint web JWT sessions
- **Bootstrap throttling**: Session minting is rate limited per client IP
- **Client-aware throttling**: Session minting is additionally limited per IP + `client_id`
- **Worker-source blocking**: Requests carrying `CF-Worker` are rejected for `/api/web/session`
- **Audience validation**: Whitelist-based client ID check
- **Issuer validation**: Prevents token reuse from other systems
- **Subject validation**: `/api/web/*` tokens must be `sub=web-session`
- **Expiry validation**: 15-minute default lifetime
- **HttpOnly cookie support**: XSS protection

### Configuration

```bash
# .env
JWT_SECRET=your-secret-key-min-32-chars
WEB_BOOTSTRAP_SECRET=shared-secret-between-downaria-and-fetchmoona
WEB_SESSION_RATE_LIMIT=20
WEB_SESSION_RATE_WINDOW=1m
JWT_ISSUER=fetchmoona
JWT_EXPIRY=15m
WEB_CLIENT_IDS=downaria-web
```

## Standalone Mode

If JWT configuration is not provided, Fetchmoona runs in standalone mode:

```bash
# No JWT config = standalone mode
POST /api/v1/extract  # Works without auth
POST /api/v1/download # Works without auth
```

Web API endpoints (`/api/web/*`) will not be available in standalone mode.

## API Key Authentication

Protected `/api/v1/*` mode is enabled only when `API_KEYS_JSON` is configured.

Configuration:

```bash
API_KEYS_JSON=[{"key":"public-key","secret":"optional-secret","name":"default"}]
```

Behavior notes:

- requests must include `X-API-Key`
- if `API_KEYS_JSON` is not set, `/api/v1/*` remains public for backward compatibility

## Error Responses

### Missing Token
```json
{
  "success": false,
  "error": {
    "message": "missing token"
  }
}
```

### Invalid Token
```json
{
  "success": false,
  "error": {
    "message": "invalid token"
  }
}
```

### Invalid Client ID
```json
{
  "success": false,
  "error": {
    "message": "invalid client ID"
  }
}
```

### Invalid Issuer
```json
{
  "success": false,
  "error": {
    "message": "invalid issuer"
  }
}
```

### Invalid Audience
```json
{
  "success": false,
  "error": {
    "message": "invalid audience"
  }
}
```

## Best Practices

### Production Deployment
- Keep `JWT_SECRET` at least 32 characters
- Use environment variables or secret managers
- Never commit secrets to version control
- Use HTTPS in production

### Frontend Integration
- Use HttpOnly cookies for browser clients
- Implement token refresh before expiry
- Cache tokens in memory (see `src/infra/api/session.ts` in DownAria)
- Handle 401 responses gracefully

### Client ID Management
- Use descriptive client IDs (e.g., `downaria-web`, `downaria-mobile`)
- Whitelist only trusted clients in `WEB_CLIENT_IDS`
- Separate client IDs for different environments

## Testing

### JWT Test
```bash
# Unit tests
go test ./internal/auth -run TestJWTAuthentication -v

# Integration test
go test ./cmd/fetchmoona -run TestAuthFlowEndToEnd -v
```

### Manual Testing
```bash
# 1. Start server with JWT config
JWT_SECRET=test-secret-key-32-chars-min \
WEB_BOOTSTRAP_SECRET=test-bootstrap-secret-key \
WEB_CLIENT_IDS=test-client \
go run ./cmd/fetchmoona

# 2. Create session
curl -X POST http://localhost:8080/api/web/session \
  -H "Content-Type: application/json" \
  -d '{"client_id":"test-client"}'

# 3. Use token
TOKEN="<token-from-step-2>"
curl -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://x.com/user/status/123"}' \
  http://localhost:8080/api/web/extract
```

## Implementation Details

### Code Structure
```
cmd/fetchmoona/
├── auth.go        - auth routing, bootstrap session handler, and mode wiring

internal/auth/
├── auth.go        - shared auth types and in-memory stores
├── hmac.go        - HMAC authenticator primitives
├── jwt.go         - JWT authenticator primitives
└── middleware.go  - HTTP middleware for token and API-key validation
```

### Session Flow
1. Frontend calls `POST /api/web/session` with `client_id`
2. Backend validates client ID against whitelist
3. Backend creates JWT with claims (issuer, audience, expiry)
4. Backend returns token + expiry duration
5. Frontend caches token in memory
6. Frontend includes token in all subsequent requests
7. Backend validates token on each request
8. Frontend refreshes token before expiry

### Middleware Behavior
- Checks `Authorization: Bearer <token>` header first
- Falls back to `session` cookie if header not present
- Returns 401 if token missing or invalid
- Validates issuer, audience, and expiry claims
- Passes request to handler if valid
