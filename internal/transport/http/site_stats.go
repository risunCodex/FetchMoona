package http

import (
	"net/http"

	"fetchmoona/internal/accounts"
)

// siteStatsHandler serves GET /v1/internal/stats.
type siteStatsHandler struct {
	store *accounts.Store
}

// handleStats returns aggregated site statistics for the public homepage.
func (h *siteStatsHandler) handleStats(w http.ResponseWriter, r *http.Request) {
	stats, err := h.store.GetSiteStats(r.Context())
	if err != nil {
		respondErr(r, w, http.StatusInternalServerError, "ERR_INTERNAL", "Terjadi kesalahan internal")
		return
	}
	respondOK(r, w, stats)
}
