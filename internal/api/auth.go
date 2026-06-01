package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/config"
)

// sessionToken is generated once on server startup and rotates on restart.
// Clients must fetch it via the internal /api/v1/auth/session endpoint.
var (
	sessionToken     string
	sessionTokenOnce sync.Once
)

// initSessionToken generates a cryptographically random session token.
// crypto/rand failure is fatal — a predictable session token would undermine
// the entire auth layer, so we never fall back to a guessable value.
func initSessionToken() string {
	sessionTokenOnce.Do(func() {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			panic(fmt.Sprintf("auth: crypto/rand failed generating session token: %v", err))
		}
		sessionToken = hex.EncodeToString(b)
	})
	return sessionToken
}

// GetSessionToken returns the current session token (for internal use).
func GetSessionToken() string {
	return initSessionToken()
}

// nonceStore tracks recently seen nonces to prevent replay attacks.
type nonceStore struct {
	mu        sync.Mutex
	seen      map[string]time.Time
	maxSize   int
	maxAge    time.Duration
	lastPurge time.Time
}

func newNonceStore(maxSize int, maxAge time.Duration) *nonceStore {
	return &nonceStore{
		seen:      make(map[string]time.Time),
		maxSize:   maxSize,
		maxAge:    maxAge,
		lastPurge: time.Now(),
	}
}

// check returns true if the nonce is fresh (not seen before).
// Returns false if it's a replay.
func (ns *nonceStore) check(nonce string) bool {
	ns.mu.Lock()
	defer ns.mu.Unlock()

	// Periodic purge of expired nonces.
	if time.Since(ns.lastPurge) > time.Minute {
		ns.purge()
		ns.lastPurge = time.Now()
	}

	// Reject if already seen.
	if _, exists := ns.seen[nonce]; exists {
		return false
	}

	// Fail-closed if store is full (possible DoS, but safe).
	if len(ns.seen) >= ns.maxSize {
		ns.purge()
		if len(ns.seen) >= ns.maxSize {
			return false
		}
	}

	ns.seen[nonce] = time.Now()
	return true
}

func (ns *nonceStore) purge() {
	cutoff := time.Now().Add(-ns.maxAge)
	for k, t := range ns.seen {
		if t.Before(cutoff) {
			delete(ns.seen, k)
		}
	}
}

// challengeStore manages single-use challenges for challenge-response auth.
type challengeStore struct {
	mu         sync.Mutex
	challenges map[string]time.Time
	maxAge     time.Duration
}

func newChallengeStore(maxAge time.Duration) *challengeStore {
	return &challengeStore{
		challenges: make(map[string]time.Time),
		maxAge:     maxAge,
	}
}

// issue creates a new challenge and returns it.
func (cs *challengeStore) issue() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("auth: crypto/rand failed generating challenge: %v", err))
	}
	challenge := hex.EncodeToString(b)

	cs.mu.Lock()
	defer cs.mu.Unlock()

	// Purge expired challenges.
	cutoff := time.Now().Add(-cs.maxAge)
	for k, t := range cs.challenges {
		if t.Before(cutoff) {
			delete(cs.challenges, k)
		}
	}

	cs.challenges[challenge] = time.Now()
	return challenge
}

// verify checks and consumes a challenge. Returns true if valid.
func (cs *challengeStore) verify(challenge string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	created, exists := cs.challenges[challenge]
	if !exists {
		return false
	}

	// Check expiry.
	if time.Since(created) > cs.maxAge {
		delete(cs.challenges, challenge)
		return false
	}

	// Consume (single-use).
	delete(cs.challenges, challenge)
	return true
}

// AuthSystem holds all authentication state.
type AuthSystem struct {
	cfg        config.Config
	log        *slog.Logger
	nonces     *nonceStore
	challenges *challengeStore
}

// NewAuthSystem initializes the full auth system.
func NewAuthSystem(cfg config.Config, log *slog.Logger) *AuthSystem {
	// Initialize session token on creation.
	initSessionToken()

	log.Info("auth system initialized",
		slog.Bool("api_key", cfg.APIKey != ""),
		slog.Bool("hmac", cfg.HMACSecret != ""),
		slog.Bool("session_token", true),
		slog.Bool("nonce_replay", true),
		slog.Bool("challenge_response", true),
	)

	return &AuthSystem{
		cfg:        cfg,
		log:        log,
		nonces:     newNonceStore(50000, cfg.HMACMaxAge),
		challenges: newChallengeStore(30 * time.Second), // challenges expire in 30s
	}
}

// ChallengeHandler returns a new challenge for challenge-response auth.
// GET /api/v1/auth/challenge
func (a *AuthSystem) ChallengeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		challenge := a.challenges.issue()
		WriteSuccess(w, map[string]string{"challenge": challenge}, 0)
	}
}

// SessionHandler returns the current session token (internal-only endpoint).
// GET /api/v1/auth/session
func (a *AuthSystem) SessionHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		WriteSuccess(w, map[string]string{"session_token": sessionToken}, 0)
	}
}

// Middleware returns the full auth middleware stack.
// Validates in order: API Key → Session Token → Nonce → HMAC → Challenge-Response
func (a *AuthSystem) Middleware() Middleware {
	apiKey := a.cfg.APIKey
	hmacSecret := a.cfg.HMACSecret

	// If no API key configured, skip auth entirely (dev mode without key).
	if apiKey == "" && hmacSecret == "" {
		a.log.Warn("api auth: no API_KEY or HMAC_SECRET configured — auth disabled")
		return func(next http.Handler) http.Handler { return next }
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Public endpoints exempt from auth.
			if r.URL.Path == "/health" ||
				r.URL.Path == "/api/v1/auth/challenge" ||
				r.URL.Path == "/api/v1/auth/session" {
				next.ServeHTTP(w, r)
				return
			}

			// --- Step 1: Validate API Key ---
			if apiKey != "" {
				clientKey := r.Header.Get("X-API-Key")
				if clientKey == "" {
					a.log.Warn("auth: missing X-API-Key",
						slog.String("path", r.URL.Path),
						slog.String("ip", clientIP(r)),
					)
					WriteError(w, http.StatusUnauthorized, "unauthorized", "missing API key", 0)
					return
				}
				if subtle.ConstantTimeCompare([]byte(clientKey), []byte(apiKey)) != 1 {
					a.log.Warn("auth: invalid X-API-Key",
						slog.String("path", r.URL.Path),
						slog.String("ip", clientIP(r)),
					)
					WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid API key", 0)
					return
				}
			}

			// --- Step 2: Validate Session Token ---
			clientSession := r.Header.Get("X-Session-Token")
			if clientSession == "" {
				a.log.Warn("auth: missing X-Session-Token",
					slog.String("path", r.URL.Path),
					slog.String("ip", clientIP(r)),
				)
				WriteError(w, http.StatusUnauthorized, "unauthorized", "missing session token", 0)
				return
			}
			if subtle.ConstantTimeCompare([]byte(clientSession), []byte(sessionToken)) != 1 {
				a.log.Warn("auth: invalid session token (server may have restarted)",
					slog.String("path", r.URL.Path),
					slog.String("ip", clientIP(r)),
				)
				WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid session token", 0)
				return
			}

			// --- Step 3: Validate Nonce (anti-replay) ---
			nonce := r.Header.Get("X-Nonce")
			if nonce == "" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "missing nonce", 0)
				return
			}
			if len(nonce) < 8 || len(nonce) > 64 {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid nonce format", 0)
				return
			}
			if !a.nonces.check(nonce) {
				a.log.Warn("auth: nonce replay detected",
					slog.String("path", r.URL.Path),
					slog.String("ip", clientIP(r)),
					slog.String("nonce", nonce[:8]),
				)
				WriteError(w, http.StatusUnauthorized, "unauthorized", "nonce already used", 0)
				return
			}

			// --- Step 4: Validate HMAC Signature (includes nonce in payload) ---
			if hmacSecret != "" {
				signature := r.Header.Get("X-Signature")
				timestamp := r.Header.Get("X-Timestamp")

				if signature == "" || timestamp == "" {
					WriteError(w, http.StatusUnauthorized, "unauthorized", "missing signature headers", 0)
					return
				}

				// Validate timestamp freshness.
				ts, err := strconv.ParseInt(timestamp, 10, 64)
				if err != nil {
					WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid timestamp", 0)
					return
				}
				requestTime := time.Unix(ts, 0)
				age := time.Since(requestTime)
				if age < 0 {
					age = -age
				}
				if age > a.cfg.HMACMaxAge {
					a.log.Warn("auth: timestamp expired",
						slog.String("path", r.URL.Path),
						slog.Duration("age", age),
					)
					WriteError(w, http.StatusUnauthorized, "unauthorized", "request expired", 0)
					return
				}

				// Read body for signature verification.
				var body []byte
				if r.Body != nil {
					body, err = io.ReadAll(r.Body)
					if err != nil {
						WriteError(w, http.StatusBadRequest, "bad_request", "cannot read body", 0)
						return
					}
					r.Body = io.NopCloser(strings.NewReader(string(body)))
				}

				// Payload now includes nonce for binding.
				// FORMAT: METHOD:PATH:TIMESTAMP:NONCE:BODY
				payload := fmt.Sprintf("%s:%s:%s:%s:%s", r.Method, r.URL.Path, timestamp, nonce, string(body))
				expectedSig := computeHMAC(payload, hmacSecret)

				if !hmac.Equal([]byte(signature), []byte(expectedSig)) {
					a.log.Warn("auth: invalid HMAC signature",
						slog.String("path", r.URL.Path),
						slog.String("ip", clientIP(r)),
					)
					WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid signature", 0)
					return
				}
			}

			// --- Step 5: Challenge-Response (optional, for sensitive endpoints) ---
			// If X-Challenge and X-Challenge-Solution headers are present, verify them.
			// This is optional — not all requests need it, but it adds extra proof-of-liveness.
			challenge := r.Header.Get("X-Challenge")
			solution := r.Header.Get("X-Challenge-Solution")
			if challenge != "" && solution != "" {
				// Verify the challenge is valid (was issued by us).
				if !a.challenges.verify(challenge) {
					a.log.Warn("auth: invalid or expired challenge",
						slog.String("path", r.URL.Path),
						slog.String("ip", clientIP(r)),
					)
					WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid challenge", 0)
					return
				}

				// Verify solution: SHA256(challenge + hmacSecret + timestamp)
				timestamp := r.Header.Get("X-Timestamp")
				expectedSolution := sha256Hex(challenge + hmacSecret + timestamp)
				if subtle.ConstantTimeCompare([]byte(solution), []byte(expectedSolution)) != 1 {
					a.log.Warn("auth: invalid challenge solution",
						slog.String("path", r.URL.Path),
						slog.String("ip", clientIP(r)),
					)
					WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid challenge solution", 0)
					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

// computeHMAC generates HMAC-SHA256 hex digest for the given payload.
func computeHMAC(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// sha256Hex returns the SHA-256 hex digest of a string.
func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
