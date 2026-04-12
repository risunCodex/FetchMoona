package api

import (
	"encoding/json"
	"net/http"
	"time"

	"fetchmoona/internal/extract"
)

func WriteSuccess(w http.ResponseWriter, data interface{}, start time.Time) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":          true,
		"response_time_ms": time.Since(start).Milliseconds(),
		"data":             data,
	})
}

func WriteError(w http.ResponseWriter, status int, message string, start time.Time) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":          false,
		"response_time_ms": time.Since(start).Milliseconds(),
		"error": map[string]interface{}{
			"message": message,
		},
	})
}

func WriteExtractError(w http.ResponseWriter, err error, start time.Time) {
	appErr, ok := err.(*extract.AppError)
	if !ok {
		WriteError(w, http.StatusInternalServerError, err.Error(), start)
		return
	}
	
	status := http.StatusInternalServerError
	switch appErr.Kind {
	case extract.KindInvalidInput:
		status = http.StatusBadRequest
	case extract.KindUnsupportedPlatform:
		status = http.StatusBadRequest
	case extract.KindAuthRequired:
		status = http.StatusUnauthorized
	case extract.KindUpstreamFailure:
		status = http.StatusBadGateway
	case extract.KindTimeout:
		status = http.StatusGatewayTimeout
	}
	
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":          false,
		"response_time_ms": time.Since(start).Milliseconds(),
		"error": map[string]interface{}{
			"kind":      appErr.Kind,
			"code":      appErr.Code,
			"message":   appErr.Message,
			"retryable": appErr.Retryable,
		},
	})
}
