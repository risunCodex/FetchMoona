package extract

import "fmt"

// ErrorKind classifies extraction errors for API responses
type ErrorKind string

const (
	KindAuthRequired ErrorKind = "auth_required"
	KindNoMedia      ErrorKind = "no_media"
	KindUnsupported  ErrorKind = "unsupported_platform"
	KindUpstream     ErrorKind = "upstream_error"
	KindTimeout      ErrorKind = "timeout"
	KindBadRequest   ErrorKind = "bad_request"
)

// ExtractError is a typed error with a Kind for client classification
type ExtractError struct {
	Kind    ErrorKind
	Message string
	Err     error
}

func (e *ExtractError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Kind, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Kind, e.Message)
}

func (e *ExtractError) Unwrap() error {
	return e.Err
}

// Helper constructors

func AuthRequired() error {
	return &ExtractError{Kind: KindAuthRequired, Message: "authentication required"}
}

func NoMedia() error {
	return &ExtractError{Kind: KindNoMedia, Message: "no media found"}
}

func Unsupported(url string) error {
	return &ExtractError{Kind: KindUnsupported, Message: fmt.Sprintf("no extractor for URL: %s", url)}
}

func Upstream(msg string, err error) error {
	return &ExtractError{Kind: KindUpstream, Message: msg, Err: err}
}

func Timeout(msg string) error {
	return &ExtractError{Kind: KindTimeout, Message: msg}
}

func BadRequest(msg string) error {
	return &ExtractError{Kind: KindBadRequest, Message: msg}
}
