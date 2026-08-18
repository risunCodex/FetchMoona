package http

import (
	"errors"
	"net/http"
	"time"
)

// ErrorCode is the stable public error code returned in the JSON envelope.
// A small fixed set covers all HTTP failure families.
type ErrorCode string

const (
	// ErrorCodeInvalidRequest is a generic malformed or semantically invalid request.
	ErrorCodeInvalidRequest ErrorCode = "invalid_request"
	// ErrorCodeInvalidJSON is a malformed JSON body.
	ErrorCodeInvalidJSON ErrorCode = "invalid_json"
	// ErrorCodeInvalidField is a field with an invalid value/type.
	ErrorCodeInvalidField ErrorCode = "invalid_field"
	// ErrorCodeUnknownField is a request containing fields not part of the schema.
	ErrorCodeUnknownField ErrorCode = "unknown_field"
	// ErrorCodeMultipleValues is a request body containing more than one JSON value.
	ErrorCodeMultipleValues ErrorCode = "multiple_values"
	// ErrorCodeTrailingData is a request body with non-whitespace content after the JSON value.
	ErrorCodeTrailingData ErrorCode = "trailing_data"
	// ErrorCodeInvalidContentType is a request missing an allowed JSON content type.
	ErrorCodeInvalidContentType ErrorCode = "invalid_content_type"
	// ErrorCodeRequestBodyTooLarge is a request exceeding the route body limit.
	ErrorCodeRequestBodyTooLarge ErrorCode = "request_body_too_large"

	// ErrorCodeUnauthorized is an HMAC/API-key/session failure with no retry.
	ErrorCodeUnauthorized ErrorCode = "unauthorized"
	// ErrorCodeForbidden is a caller that lacks authority for the operation.
	ErrorCodeForbidden ErrorCode = "forbidden"
	// ErrorCodeNotFound is a missing resource. Used only where non-enumerating.
	ErrorCodeNotFound ErrorCode = "not_found"
	// ErrorCodeConflict is an idempotency/task-terminal/duplicate conflict.
	ErrorCodeConflict ErrorCode = "conflict"
	// ErrorCodeRateLimited is a rate-limit exhaustion (too many requests).
	ErrorCodeRateLimited ErrorCode = "rate_limited"
	// ErrorCodeQuotaExhausted is an extract/daily entitlement exhaustion.
	ErrorCodeQuotaExhausted ErrorCode = "quota_exhausted"
	// ErrorCodeCapacityExhausted is shared runtime capacity saturation.
	ErrorCodeCapacityExhausted ErrorCode = "capacity_exhausted"
	// ErrorCodeInsufficientDisk is disk-pressure admission rejection.
	ErrorCodeInsufficientDisk ErrorCode = "insufficient_disk"
	// ErrorCodeProviderTimeout is an upstream provider timeout.
	ErrorCodeProviderTimeout ErrorCode = "provider_timeout"
	// ErrorCodeProviderUpstream is a provider/upstream failure.
	ErrorCodeProviderUpstream ErrorCode = "provider_upstream"
	// ErrorCodeDependencyUnavailable is a required dependency that is unavailable.
	ErrorCodeDependencyUnavailable ErrorCode = "dependency_unavailable"
	// ErrorCodeServiceError is an unexpected internal error (redacted).
	ErrorCodeServiceError ErrorCode = "service_error"

	// ErrorCodeRecentAuthRequired is a sensitive action missing a recent-auth proof.
	ErrorCodeRecentAuthRequired ErrorCode = "recent_auth_required"
	// ErrorCodeSessionRevoked is a session whose authority was revoked.
	ErrorCodeSessionRevoked ErrorCode = "session_revoked"
	// ErrorCodeSessionInvalid is a session that is invalid or expired.
	ErrorCodeSessionInvalid ErrorCode = "session_invalid"
	// ErrorCodeIdempotencyConflict is an idempotency key/body mismatch.
	ErrorCodeIdempotencyConflict ErrorCode = "idempotency_conflict"
	// ErrorCodeTaskTerminal is an operation on a task already in a terminal state.
	ErrorCodeTaskTerminal ErrorCode = "task_terminal"
)

// DomainError is the typed error used across all HTTP handlers and service
// boundaries. Handler code classifies errors with errors.As, never by
// strings.Contains on the internal cause.
type DomainError struct {
	Code ErrorCode
	// HTTPStatus is the HTTP status to return to the client.
	HTTPStatus int
	// SafeMessage is a user-facing message with no internal details.
	SafeMessage string
	// Cause is the underlying error; it is only available for structured logs
	// and is never serialized into the public envelope.
	Cause error
	// RetryAfter, when > 0, is the number of seconds the client should wait
	// before retrying. Only present on typed overload/rate conditions.
	RetryAfter time.Duration
}

func (e *DomainError) Error() string {
	if e.Cause != nil {
		return string(e.Code) + ": " + e.Cause.Error()
	}
	return string(e.Code) + ": " + e.SafeMessage
}

func (e *DomainError) Unwrap() error { return e.Cause }

// NewDomainError constructs a *DomainError with a safe message.
func NewDomainError(code ErrorCode, status int, safeMessage string, cause error, retryAfter time.Duration) *DomainError {
	return &DomainError{
		Code:        code,
		HTTPStatus:  status,
		SafeMessage: safeMessage,
		Cause:       cause,
		RetryAfter:  retryAfter,
	}
}

// MustNew returns a *DomainError for an internal service failure. The safe
// message is generic and the cause is retained for logging only.
func MustNew(code ErrorCode, cause error) *DomainError {
	return NewDomainError(code, http.StatusInternalServerError, "an internal error occurred", cause, 0)
}

// AsDomain extracts a *DomainError from an error chain. It returns nil if the
// chain does not contain one.
func AsDomain(err error) *DomainError {
	var de *DomainError
	if errors.As(err, &de) {
		return de
	}
	return nil
}
