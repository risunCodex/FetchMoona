package extract

// Shared error message constants for consistent error reporting across platform extractors.
const (
	ErrMsgInvalidURL      = "invalid url"
	ErrMsgUpstreamFailure = "upstream request failed"
	ErrMsgNoMediaFound    = "no media found"
	ErrMsgAuthRequired    = "authentication required"

	ErrCodeNoMedia      = "selector_empty_result"
	ErrCodeAuthRequired = "auth_required"
)
