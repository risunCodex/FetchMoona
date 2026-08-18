package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

// decodeOptions controls how DecodeJSON treats the request body.
type DecodeOptions struct {
	// MaxBytes is the maximum request body length in bytes.
	// A negative value means "no limit" (only used internally; routes
	// always provide an explicit positive bound).
	MaxBytes int64

	// RequireJSON forces an `application/json` content type. When false,
	// the request may carry no body at all (e.g. optional fields).
	RequireJSON bool
}

// DecodeMessages construct the route-appropriate DecodeOptions.
var (
	// Options for strict JSON-only request bodies (auth, account, media).
	StrictJSON = DecodeOptions{MaxBytes: 256 * 1024, RequireJSON: true} // 256 KB
	// Options for optional JSON bodies (e.g. rotate API key allows empty body).
	OptionalJSON = DecodeOptions{MaxBytes: 256 * 1024, RequireJSON: false}
)

// DecodeJSON decodes a single strict JSON value from the request body into T.
// It enforces:
//   - allowed content type when RequireJSON is set
//   - request body size bound via MaxBytes
//   - DisallowUnknownFields (rejects unknown JSON fields)
//   - exactly one JSON value (multiple, trailing, or malformed values rejected)
//
// It returns a *DomainError with code `invalid_request` on strict failures
// and `invalid_json` for malformed payloads. The error is always domain-typed
// so handlers can classify via errors.As without string matching.
func DecodeJSON[T any](w http.ResponseWriter, r *http.Request, options DecodeOptions) (T, error) {
	var zero T

	if options.RequireJSON {
		if err := requireJSONContentType(r); err != nil {
			return zero, err
		}
	}

	if r.Body == nil || r.Body == http.NoBody {
		if options.RequireJSON {
			return zero, NewDomainError(ErrorCodeInvalidRequest, http.StatusBadRequest, "request body is required", nil, 0)
		}
		return zero, nil
	}

	// Apply route byte bound to the body reader.
	if options.MaxBytes > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, options.MaxBytes)
	}

	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return zero, NewDomainError(ErrorCodeRequestBodyTooLarge, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body exceeds %d bytes", maxErr.Limit), err, 0)
		}
		return zero, NewDomainError(ErrorCodeInvalidRequest, http.StatusBadRequest, "could not read request body", err, 0)
	}

	// Empty after a body was present? Only if content length was zero.
	if len(bytes.TrimSpace(raw)) == 0 && !options.RequireJSON {
		return zero, nil
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return zero, NewDomainError(ErrorCodeInvalidRequest, http.StatusBadRequest, "request body is required", nil, 0)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	var out T
	if err := dec.Decode(&out); err != nil {
		var unknownErr *json.UnmarshalTypeError
		var syntaxErr *json.SyntaxError
		switch {
		case errors.As(err, &unknownErr):
			return zero, NewDomainError(ErrorCodeInvalidField, http.StatusBadRequest, fmt.Sprintf("invalid value for field %q", unknownErr.Field), err, 0)
		case errors.As(err, &syntaxErr):
			return zero, NewDomainError(ErrorCodeInvalidJSON, http.StatusBadRequest, "invalid JSON body", err, 0)
		default:
			// unknown field is detected by Decode returning *json.UnmarshalTypeError? No—
			// DisallowUnknownFields returns a special error type we must catch.
			var unknownFieldErr *json.UnmarshalTypeError
			if errors.As(err, &unknownFieldErr) {
				return zero, NewDomainError(ErrorCodeInvalidField, http.StatusBadRequest, fmt.Sprintf("invalid value for field %q", unknownFieldErr.Field), err, 0)
			}
			if strings.Contains(err.Error(), "unknown field") {
				return zero, NewDomainError(ErrorCodeUnknownField, http.StatusBadRequest, "request contains unknown fields", err, 0)
			}
			return zero, NewDomainError(ErrorCodeInvalidJSON, http.StatusBadRequest, "invalid JSON body", err, 0)
		}
	}

	// Verify there is no trailing non-whitespace content after the value.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			// A second JSON value was decoded successfully → multiple values.
			return zero, NewDomainError(ErrorCodeMultipleValues, http.StatusBadRequest, "multiple JSON values are not allowed", nil, 0)
		}
		// Any other error means trailing non-JSON data after the value.
		return zero, NewDomainError(ErrorCodeTrailingData, http.StatusBadRequest, "trailing data after JSON body", err, 0)
	}

	return out, nil
}

// requireJSONContentType validates that the request Content-Type is
// `application/json` (with optional charset/parameters).
func requireJSONContentType(r *http.Request) error {
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		return NewDomainError(ErrorCodeInvalidContentType, http.StatusUnsupportedMediaType, "Content-Type application/json is required", nil, 0)
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return NewDomainError(ErrorCodeInvalidContentType, http.StatusUnsupportedMediaType, "Content-Type application/json is required", err, 0)
	}
	if mediaType != "application/json" {
		return NewDomainError(ErrorCodeInvalidContentType, http.StatusUnsupportedMediaType, "Content-Type application/json is required", nil, 0)
	}
	return nil
}

// DecodeJSONBody is a convenience wrapper for routes that always require a
// strict JSON body.
func DecodeJSONBody[T any](w http.ResponseWriter, r *http.Request) (T, error) {
	return DecodeJSON[T](w, r, StrictJSON)
}
