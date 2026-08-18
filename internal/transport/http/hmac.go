package http

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	canonicalRequestVersionV2 = "DOWNARIA-HMAC-V2"
	defaultHMACMaxAge         = 5 * time.Minute
)

type trustedWebContext struct {
	IdempotencyKey string             `json:"idempotencyKey,omitempty"`
	RecentAuth     *trustedRecentAuth `json:"recentAuth,omitempty"`
}

type trustedRecentAuth struct {
	Action          string `json:"action"`
	AuthenticatedAt int64  `json:"authenticatedAt"`
	SessionVersion  int64  `json:"sessionVersion"`
}

type trustedWebEnvelope struct {
	Request json.RawMessage    `json:"request"`
	Context *trustedWebContext `json:"context,omitempty"`
}

const nonceStoreCapacity = 50_000
const nonceShardCount = 16

type nonceShard struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

// nonceStoreInterface abstracts the anti-replay nonce check. The default
// implementation is sharded process-local; production multi-instance deployments
// SHOULD use RedisNonceStore when REDIS_URL is present.
type nonceStoreInterface interface {
	consume(nonce string) bool
}

// deadNonceStore always rejects. It is installed in production when REDIS_URL
// is configured but the Redis connection cannot be established, so the HMAC
// system fails closed rather than silently falling back to a process-local
// store that would create a multi-instance replay hole.
type deadNonceStore struct{}

func (deadNonceStore) consume(string) bool { return false }

const redisNoncePrefix = "fetchmoona:hmac:nonce:"

// RedisNonceStore implements anti-replay nonce verification backed by Redis.
// It uses SET NX EX to atomically test-and-set, which is safe across
// replicas. On Redis errors it fails closed (returns false = reject).
type RedisNonceStore struct {
	client redis.UniversalClient
	maxAge time.Duration
}

// NewRedisNonceStore connects to a Redis endpoint and verifies connectivity.
func NewRedisNonceStore(ctx context.Context, redisURL string, maxAge time.Duration) (*RedisNonceStore, error) {
	if strings.TrimSpace(redisURL) == "" {
		return nil, fmt.Errorf("hmac: Redis URL is required for nonce store")
	}
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("hmac: parse Redis URL: %w", err)
	}
	client := redis.NewClient(options)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("hmac: Redis unavailable: %w", err)
	}
	return &RedisNonceStore{client: client, maxAge: maxAge}, nil
}

// consume atomically records the nonce via SET NX EX. Returns false on
// replay, Redis error, or when the command result is ambiguous.
func (s *RedisNonceStore) consume(nonce string) bool {
	key := redisNoncePrefix + nonce
	ok, err := s.client.SetNX(context.Background(), key, "1", s.maxAge).Result()
	if err != nil {
		return false
	}
	return ok
}

// Close releases the Redis connection pool.
func (s *RedisNonceStore) Close() error {
	return s.client.Close()
}

// nonceStore records accepted nonces for one HMAC validity window. It is
// sharded to reduce lock contention and remains bounded across all shards.
type nonceStore struct {
	shards   [nonceShardCount]nonceShard
	capacity int
	count    int
	maxAge   time.Duration
	mu       sync.Mutex // protects count; acquired after an individual shard lock
}

func newNonceStore(capacity int, maxAge time.Duration) *nonceStore {
	ns := &nonceStore{capacity: capacity, maxAge: maxAge}
	for i := range ns.shards {
		ns.shards[i].seen = make(map[string]time.Time)
	}
	return ns
}

func (ns *nonceStore) shardIndex(nonce string) uint8 {
	var h uint32 = 2166136261
	for i := 0; i < len(nonce) && i < 16; i++ {
		h ^= uint32(nonce[i])
		h *= 16777619
	}
	return uint8(h % nonceShardCount)
}

// consume atomically records a nonce after its HMAC has been verified. It
// returns false for replays and when the bounded store is at capacity.
func (ns *nonceStore) consume(nonce string) bool {
	shard := &ns.shards[ns.shardIndex(nonce)]
	shard.mu.Lock()

	ns.mu.Lock()
	ns.purgeShardLocked(shard, time.Now())
	if _, exists := shard.seen[nonce]; exists {
		ns.mu.Unlock()
		shard.mu.Unlock()
		return false
	}
	if ns.count < ns.capacity {
		shard.seen[nonce] = time.Now()
		ns.count++
		ns.mu.Unlock()
		shard.mu.Unlock()
		return true
	}
	ns.mu.Unlock()
	shard.mu.Unlock()

	// Entries in another shard may have expired. Perform a complete cleanup
	// before failing closed at capacity.
	ns.purgeAllShards()

	shard.mu.Lock()
	defer shard.mu.Unlock()
	ns.mu.Lock()
	defer ns.mu.Unlock()
	ns.purgeShardLocked(shard, time.Now())
	if _, exists := shard.seen[nonce]; exists || ns.count >= ns.capacity {
		return false
	}
	shard.seen[nonce] = time.Now()
	ns.count++
	return true
}

// purgeShardLocked removes entries past the replay window. The caller holds
// both shard.mu and ns.mu.
func (ns *nonceStore) purgeShardLocked(shard *nonceShard, now time.Time) {
	cutoff := now.Add(-ns.maxAge)
	for nonce, usedAt := range shard.seen {
		if usedAt.Before(cutoff) {
			delete(shard.seen, nonce)
			ns.count--
		}
	}
}

func (ns *nonceStore) purgeAllShards() {
	now := time.Now()
	for i := range ns.shards {
		shard := &ns.shards[i]
		shard.mu.Lock()
		ns.mu.Lock()
		ns.purgeShardLocked(shard, now)
		ns.mu.Unlock()
		shard.mu.Unlock()
	}
}

// AuthSystem owns the state needed to authenticate Nuxt-originated ingress.
type AuthSystem struct {
	keyring     map[string][]byte
	activeKID   string
	maxAge      time.Duration
	log         *slog.Logger
	nonces      nonceStoreInterface
	redisCloser func() error // non-nil when RedisNonceStore is in use
}

// NewAuthSystem initializes the HMAC verifier and expiry cleanup. Internal
// routes fail closed when the keyring is absent or invalid.
//
// Nonce store selection:
//   - REDIS_URL set + Redis reachable → Redis-backed (multi-instance safe).
//   - REDIS_URL set + Redis unreachable → dead store (fail closed on every
//     request; no silent fallback to process-local).
//   - REDIS_URL absent → process-local sharded map. Logs a warn in
//     production because this implies single-instance deployment.
func newAuthSystem(ctx context.Context, keyring map[string][]byte, activeKID string, configuredMaxAge time.Duration, log *slog.Logger) *AuthSystem {
	if log == nil {
		log = slog.Default()
	}
	maxAge := configuredMaxAge
	if maxAge <= 0 {
		maxAge = defaultHMACMaxAge
	}

	auth := &AuthSystem{
		keyring:   cloneHMACKeyring(keyring),
		activeKID: activeKID,
		maxAge:    maxAge,
		log:       log,
	}

	isProduction := strings.EqualFold(os.Getenv("APP_ENV"), "production")
	redisURL := strings.TrimSpace(os.Getenv("REDIS_URL"))

	if redisURL != "" {
		rs, err := NewRedisNonceStore(ctx, redisURL, maxAge)
		if err != nil {
			// A configured Redis endpoint is an explicit replay-store
			// requirement. Never fall back to a process-local store after
			// connection failure, even in development.
			log.Error("hmac: Redis nonce store unavailable; HMAC nonce verification disabled (all requests will be rejected)",
				slog.String("error", err.Error()),
				slog.String("redis_url", redactRedisURL(redisURL)))
			auth.nonces = deadNonceStore{}
		} else {
			auth.nonces = rs
			auth.redisCloser = rs.Close
			log.Info("hmac: Redis nonce store initialized", slog.String("redis_url", redactRedisURL(redisURL)))
		}
	}

	// If no store assigned yet, use process-local. This path is taken only when
	// REDIS_URL is absent.
	if auth.nonces == nil {
		auth.nonces = newNonceStore(nonceStoreCapacity, maxAge)

		cleanupEvery := maxAge / 2
		if cleanupEvery <= 0 {
			cleanupEvery = time.Second
		}
		go func() {
			ticker := time.NewTicker(cleanupEvery)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if ns, ok := auth.nonces.(*nonceStore); ok {
						ns.purgeAllShards()
					}
				}
			}
		}()

		if isProduction {
			log.Warn("hmac: process-local nonce store in production (REDIS_URL not set); single-instance deployment assumed")
		}
	}

	log.Info("internal HMAC auth initialized",
		slog.Bool("hmac_configured", validHMACKeyring(auth.keyring, auth.activeKID) == nil),
		slog.String("hmac_active_kid", auth.activeKID),
		slog.Bool("nonce_replay", auth.redisCloser != nil || redisURL == ""),
		slog.Bool("nonce_redis", auth.redisCloser != nil),
	)
	return auth
}

// redactRedisURL returns a safe log prefix without credentials.
func redactRedisURL(raw string) string {
	if idx := strings.LastIndex(raw, "@"); idx >= 0 && idx < len(raw)-1 {
		return raw[:strings.Index(raw, "//")+2] + "***@" + raw[idx+1:]
	}
	return raw
}

// InternalHMACAuth authenticates Nuxt-facing web and operator ingress. It
// restores the original raw body for handlers after verification.
func (a *AuthSystem) InternalHMACAuth() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if validHMACKeyring(a.keyring, a.activeKID) != nil {
				authorized(w)
				return
			}
			timestamp, nonce, signature, kid, ok := internalSigningHeaders(r)
			if !ok || !validNonce(nonce) || !validSignature(signature) {
				authorized(w)
				return
			}

			ts, err := strconv.ParseInt(timestamp, 10, 64)
			if err != nil || strconv.FormatInt(ts, 10) != timestamp {
				authorized(w)
				return
			}
			requestTime := time.Unix(ts, 0)
			now := time.Now()
			if requestTime.Before(now.Add(-a.maxAge)) || requestTime.After(now.Add(a.maxAge)) {
				authorized(w)
				return
			}
			secret, exists := a.keyring[kid]
			if !exists || len(secret) < sha256.Size {
				a.log.Warn("internal HMAC rejected", slog.String("path", r.URL.Path), slog.String("category", "key_unknown"), slog.String("kid", kid))
				authorized(w)
				return
			}

			rawBody, err := readAndRestoreBody(r)
			if err != nil {
				a.log.Warn("internal HMAC rejected", slog.String("path", r.URL.Path), slog.String("category", "body_read"))
				authorized(w)
				return
			}
			query, err := canonicalQueryFromRaw(r.URL.RawQuery)
			if err != nil {
				a.log.Warn("internal HMAC rejected", slog.String("path", r.URL.Path), slog.String("category", "query_parse"))
				authorized(w)
				return
			}
			path := r.URL.EscapedPath()
			if path == "" || !strings.HasPrefix(path, "/") {
				authorized(w)
				return
			}

			canonical, ok := canonicalRequestForIngress(r, path, query, timestamp, nonce, rawBody)
			if !ok {
				authorized(w)
				return
			}
			mac := hmac.New(sha256.New, secret)
			_, _ = mac.Write([]byte(canonical))
			expected := hex.EncodeToString(mac.Sum(nil))
			if !hmac.Equal([]byte(signature), []byte(expected)) {
				a.log.Warn("internal HMAC rejected", slog.String("path", r.URL.Path), slog.String("category", "signature"), slog.String("ip", clientIP(r)))
				authorized(w)
				return
			}
			if !a.nonces.consume(nonce) {
				a.log.Warn("internal HMAC rejected", slog.String("path", r.URL.Path), slog.String("category", "replay_or_capacity"), slog.String("ip", clientIP(r)))
				authorized(w)
				return
			}

			if strings.HasPrefix(path, "/v1/web/") {
				if err := unwrapTrustedWebEnvelope(r); err != nil {
					a.log.Warn("internal HMAC rejected", slog.String("path", r.URL.Path), slog.String("category", "trusted_context"))
					authorized(w)
					return
				}
				channel, accountID, _ := webAttributionHeaders(r)
				ctx := context.WithValue(r.Context(), internalChannelKey, channel)
				ctx = context.WithValue(ctx, internalAccountIDKey, accountID)
				if ip := r.Header.Get("X-DA-Client-IP"); ip != "" {
					ctx = context.WithValue(ctx, internalClientIPKey, ip)
				}
				r = r.WithContext(ctx)
			}
			if strings.HasPrefix(path, "/v1/internal/operator/") {
				channel, accountID, _ := webAttributionHeaders(r)
				operatorRole := operatorRoleHeader(r)
				ctx := context.WithValue(r.Context(), internalChannelKey, channel)
				ctx = context.WithValue(ctx, internalAccountIDKey, accountID)
				ctx = context.WithValue(ctx, internalOperatorRoleKey, operatorRole)
				if ip := r.Header.Get("X-DA-Client-IP"); ip != "" {
					ctx = context.WithValue(ctx, internalClientIPKey, ip)
				}
				r = r.WithContext(ctx)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func unwrapTrustedWebEnvelope(r *http.Request) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil
	}
	_, hasContext := fields["context"]
	requestRaw, hasRequest := fields["request"]
	if !hasContext && !hasRequest {
		return nil
	}
	if !hasContext || !hasRequest || len(requestRaw) == 0 || bytes.Equal(bytes.TrimSpace(requestRaw), []byte("null")) {
		return fmt.Errorf("trusted web envelope requires request and context")
	}
	var envelope trustedWebEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Context == nil {
		return fmt.Errorf("trusted web envelope is invalid")
	}
	if envelope.Context.IdempotencyKey == "" && envelope.Context.RecentAuth == nil {
		return fmt.Errorf("trusted web context is empty")
	}
	if len(fields) != 2 {
		return fmt.Errorf("trusted web envelope contains unsupported fields")
	}
	if envelope.Context.RecentAuth != nil {
		if envelope.Context.RecentAuth.Action == "" || envelope.Context.RecentAuth.AuthenticatedAt <= 0 || envelope.Context.RecentAuth.SessionVersion < 1 {
			return fmt.Errorf("trusted web recent-auth context is invalid")
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(envelope.Request))
	ctx := context.WithValue(r.Context(), trustedWebContextKey, *envelope.Context)
	*r = *r.WithContext(ctx)
	return nil
}

func authorized(w http.ResponseWriter) {
	WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
}

func internalSigningHeaders(r *http.Request) (timestamp, nonce, signature, kid string, ok bool) {
	timestampValues := r.Header.Values("X-Timestamp")
	nonceValues := r.Header.Values("X-Nonce")
	signatureValues := r.Header.Values("X-Signature")
	kidValues := r.Header.Values("X-DA-Key-ID")
	if len(timestampValues) != 1 || len(nonceValues) != 1 || len(signatureValues) != 1 || len(kidValues) != 1 {
		return "", "", "", "", false
	}
	timestamp, nonce, signature, kid = timestampValues[0], nonceValues[0], signatureValues[0], kidValues[0]
	return timestamp, nonce, signature, kid, timestamp != "" && nonce != "" && signature != "" && kid != ""
}

func cloneHMACKeyring(keyring map[string][]byte) map[string][]byte {
	if len(keyring) == 0 {
		return nil
	}
	clone := make(map[string][]byte, len(keyring))
	for kid, secret := range keyring {
		clone[kid] = append([]byte(nil), secret...)
	}
	return clone
}

func validHMACKeyring(keyring map[string][]byte, activeKID string) error {
	if len(keyring) == 0 {
		return fmt.Errorf("hmac keyring is empty")
	}
	if len(keyring) > 2 {
		return fmt.Errorf("hmac keyring may contain at most active and previous keys")
	}
	if strings.TrimSpace(activeKID) == "" {
		return fmt.Errorf("hmac active KID is required")
	}
	if _, ok := keyring[activeKID]; !ok {
		return fmt.Errorf("hmac active KID %q is not present in keyring", activeKID)
	}
	for kid, secret := range keyring {
		if strings.TrimSpace(kid) == "" {
			return fmt.Errorf("hmac key ID must not be empty")
		}
		if len(secret) < sha256.Size {
			return fmt.Errorf("hmac key %q must decode to at least %d bytes", kid, sha256.Size)
		}
	}
	return nil
}

// ValidateHMACKeyring verifies the active KID and the bounded active/previous
// key set used by the transport. Secrets are expected to already be decoded.
func ValidateHMACKeyring(keyring map[string][]byte, activeKID string) error {
	return validHMACKeyring(keyring, activeKID)
}

func validNonce(nonce string) bool {
	if len(nonce) != 32 {
		return false
	}
	for i := range nonce {
		if !((nonce[i] >= '0' && nonce[i] <= '9') || (nonce[i] >= 'a' && nonce[i] <= 'f')) {
			return false
		}
	}
	return true
}

func validSignature(signature string) bool {
	if len(signature) != sha256.Size*2 {
		return false
	}
	for i := range signature {
		if !((signature[i] >= '0' && signature[i] <= '9') || (signature[i] >= 'a' && signature[i] <= 'f')) {
			return false
		}
	}
	return true
}

func readAndRestoreBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	original := r.Body
	rawBody, err := io.ReadAll(original)
	closeErr := original.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	r.Body = io.NopCloser(bytes.NewReader(rawBody))
	return rawBody, nil
}

// CanonicalRequestV2 creates the canonical HMAC input for Nuxt web ingress.
// Channel and accountID are server-resolved attribution values, never accepted
// from a public programmatic route. operatorRole is empty for web routes.
func CanonicalRequestV2(method, escapedPath, canonicalQuery, timestamp, nonce, channel, accountID string, rawBody []byte) string {
	return canonicalRequest(canonicalRequestVersionV2, method, escapedPath, canonicalQuery, timestamp, nonce, channel, accountID, "", rawBody)
}

// CanonicalRequestV2Operator creates the canonical HMAC input for internal
// operator routes. It binds the Nuxt-resolved operator role so Go can verify
// it was HMAC-signed rather than trusting a bare header.
func CanonicalRequestV2Operator(method, escapedPath, canonicalQuery, timestamp, nonce, channel, accountID, operatorRole string, rawBody []byte) string {
	return canonicalRequest(canonicalRequestVersionV2, method, escapedPath, canonicalQuery, timestamp, nonce, channel, accountID, operatorRole, rawBody)
}

func canonicalRequest(version, method, escapedPath, canonicalQuery, timestamp, nonce, channel, accountID, operatorRole string, rawBody []byte) string {
	bodyHash := sha256.Sum256(rawBody)
	const lineCount = 10
	var canonical strings.Builder
	canonical.Grow(len(version) + len(method) + len(escapedPath) + len(canonicalQuery) + len(timestamp) + len(nonce) + len(channel) + len(accountID) + len(operatorRole) + hex.EncodedLen(sha256.Size) + lineCount)
	canonical.WriteString(version)
	canonical.WriteByte('\n')
	canonical.WriteString(strings.ToUpper(method))
	canonical.WriteByte('\n')
	canonical.WriteString(escapedPath)
	canonical.WriteByte('\n')
	canonical.WriteString(canonicalQuery)
	canonical.WriteByte('\n')
	canonical.WriteString(timestamp)
	canonical.WriteByte('\n')
	canonical.WriteString(nonce)
	canonical.WriteByte('\n')
	canonical.WriteString(channel)
	canonical.WriteByte('\n')
	canonical.WriteString(accountID)
	canonical.WriteByte('\n')
	canonical.WriteString(operatorRole)
	canonical.WriteByte('\n')
	canonical.WriteString(hex.EncodeToString(bodyHash[:]))
	return canonical.String()
}

func canonicalRequestForIngress(r *http.Request, escapedPath, canonicalQuery, timestamp, nonce string, rawBody []byte) (string, bool) {
	switch {
	case strings.HasPrefix(escapedPath, "/v1/web/"):
		channel, accountID, ok := webAttributionHeaders(r)
		if !ok {
			return "", false
		}
		return CanonicalRequestV2(r.Method, escapedPath, canonicalQuery, timestamp, nonce, channel, accountID, rawBody), true
	case strings.HasPrefix(escapedPath, "/v1/internal/operator/"):
		channel, accountID, ok := webAttributionHeaders(r)
		if !ok {
			return "", false
		}
		operatorRole := operatorRoleHeader(r)
		return CanonicalRequestV2Operator(r.Method, escapedPath, canonicalQuery, timestamp, nonce, channel, accountID, operatorRole, rawBody), true
	default:
		return "", false
	}
}

// webAttributionHeaders accepts the Nuxt-signed, server-resolved web channel.
// Account attribution is optional for guests and canonicalized when present.
func webAttributionHeaders(r *http.Request) (channel, accountID string, ok bool) {
	channelValues := r.Header.Values("X-DA-Channel")
	if len(channelValues) != 1 || channelValues[0] != "web" {
		return "", "", false
	}
	accountValues := r.Header.Values("X-DA-Account-ID")
	if len(accountValues) > 1 {
		return "", "", false
	}
	if len(accountValues) == 0 || accountValues[0] == "" {
		return "web", "", true
	}
	account, err := uuid.Parse(accountValues[0])
	if err != nil {
		return "", "", false
	}
	return "web", account.String(), true
}

// operatorRoleHeader extracts the Nuxt-signed operator role from the request.
// It returns an empty string when no operator role is present. The value is
// always signed through the HMAC and cannot be forged by the client.
func operatorRoleHeader(r *http.Request) string {
	roleValues := r.Header.Values("X-DA-Operator-Role")
	if len(roleValues) != 1 {
		return ""
	}
	role := roleValues[0]
	if role != "moderator" && role != "admin" {
		return ""
	}
	return role
}

func canonicalQueryFromRaw(rawQuery string) (string, error) {
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", err
	}
	return CanonicalQuery(values), nil
}

// CanonicalQuery RFC 3986-encodes each parsed query pair, preserves duplicate
// and value-less pairs, then sorts by encoded key and encoded value.
func CanonicalQuery(values url.Values) string {
	type pair struct{ key, value string }
	pairs := make([]pair, 0, len(values))
	for key, values := range values {
		for _, value := range values {
			pairs = append(pairs, pair{rfc3986Encode(key), rfc3986Encode(value)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].key == pairs[j].key {
			return pairs[i].value < pairs[j].value
		}
		return pairs[i].key < pairs[j].key
	})

	var canonical strings.Builder
	for i, pair := range pairs {
		if i > 0 {
			canonical.WriteByte('&')
		}
		canonical.WriteString(pair.key)
		canonical.WriteByte('=')
		canonical.WriteString(pair.value)
	}
	return canonical.String()
}

func rfc3986Encode(value string) string {
	const hexChars = "0123456789ABCDEF"
	var encoded strings.Builder
	encoded.Grow(len(value))
	for _, b := range []byte(value) {
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b == '.' || b == '~' {
			encoded.WriteByte(b)
			continue
		}
		encoded.WriteByte('%')
		encoded.WriteByte(hexChars[b>>4])
		encoded.WriteByte(hexChars[b&0x0f])
	}
	return encoded.String()
}
