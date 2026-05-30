package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// Response is the consistent JSON envelope returned by all endpoints.
type Response struct {
	OK             bool   `json:"ok"`
	Data           any    `json:"data,omitempty"`
	Error          string `json:"error,omitempty"`
	Message        string `json:"message,omitempty"`
	ResponseTimeMs int64  `json:"response_time_ms"`
}

// WriteJSON writes a Response with the given status code.
func WriteJSON(w http.ResponseWriter, status int, resp Response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		slog.Warn("api: failed to encode response", "error", err)
	}
}

// WriteSuccess writes a 200 OK success response.
func WriteSuccess(w http.ResponseWriter, data any, elapsed int64) {
	WriteJSON(w, http.StatusOK, Response{
		OK:             true,
		Data:           data,
		ResponseTimeMs: elapsed,
	})
}

// WriteError writes an error response with the given status, code, and message.
func WriteError(w http.ResponseWriter, status int, errCode, message string, elapsed int64) {
	WriteJSON(w, status, Response{
		OK:             false,
		Error:          errCode,
		Message:        message,
		ResponseTimeMs: elapsed,
	})
}
