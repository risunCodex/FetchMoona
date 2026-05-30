package api

import "net/http"

// APIError is a typed HTTP error carrying a status, machine code, and message.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string { return e.Message }

// BadRequest returns a 400 error.
func BadRequest(msg string) *APIError {
	return &APIError{Status: http.StatusBadRequest, Code: "bad_request", Message: msg}
}

// NotFound returns a 404 error.
func NotFound(msg string) *APIError {
	return &APIError{Status: http.StatusNotFound, Code: "not_found", Message: msg}
}

// TooManyRequests returns a 429 error.
func TooManyRequests() *APIError {
	return &APIError{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many requests"}
}

// InternalError returns a 500 error.
func InternalError(msg string) *APIError {
	return &APIError{Status: http.StatusInternalServerError, Code: "internal_error", Message: msg}
}

// PayloadTooLarge returns a 413 error.
func PayloadTooLarge() *APIError {
	return &APIError{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large", Message: "request body too large"}
}
