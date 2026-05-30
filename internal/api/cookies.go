package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"fetchmoona/internal/httpx/cookie"
)

// cookieHandler handles the /api/v1/cookies endpoints.
type cookieHandler struct {
	pool *cookie.Pool
	log  *slog.Logger
}

func newCookieHandler(pool *cookie.Pool, log *slog.Logger) *cookieHandler {
	return &cookieHandler{pool: pool, log: log}
}

type cookieRequest struct {
	Domain  string `json:"domain"`
	Cookies string `json:"cookies"`
}

// add handles POST /api/v1/cookies.
func (h *cookieHandler) add(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	var req cookieRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", "invalid JSON body", elapsed(start))
		return
	}
	if req.Domain == "" || req.Cookies == "" {
		WriteError(w, http.StatusBadRequest, "bad_request", "domain and cookies are required", elapsed(start))
		return
	}

	id, err := h.pool.Add(req.Domain, req.Cookies)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "bad_request", err.Error(), elapsed(start))
		return
	}
	WriteSuccess(w, map[string]string{"id": id, "domain": req.Domain}, elapsed(start))
}

// list handles GET /api/v1/cookies, omitting raw cookie values.
func (h *cookieHandler) list(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	accounts := h.pool.List()

	type accountView struct {
		ID        string    `json:"id"`
		Domain    string    `json:"domain"`
		Successes int       `json:"successes"`
		Failures  int       `json:"failures"`
		LastUsed  time.Time `json:"last_used"`
		CreatedAt time.Time `json:"created_at"`
	}

	views := make([]accountView, 0, len(accounts))
	for _, a := range accounts {
		views = append(views, accountView{
			ID:        a.ID,
			Domain:    a.Domain,
			Successes: a.Health.Successes,
			Failures:  a.Health.Failures,
			LastUsed:  a.LastUsed,
			CreatedAt: a.CreatedAt,
		})
	}
	WriteSuccess(w, views, elapsed(start))
}

// remove handles DELETE /api/v1/cookies/{id}.
func (h *cookieHandler) remove(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id := r.PathValue("id")
	if !h.pool.Remove(id) {
		WriteError(w, http.StatusNotFound, "not_found", "cookie account not found", elapsed(start))
		return
	}
	WriteSuccess(w, map[string]string{"id": id, "status": "removed"}, elapsed(start))
}
