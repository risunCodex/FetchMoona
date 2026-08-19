package http

import (
	"bytes"
	"net/http/httptest"
	"testing"
)

func FuzzStrictJSONDecoder(f *testing.F) {
	f.Add([]byte(`{"url":"https://example.com"}`))
	f.Add([]byte(`{"invalid": 123}`))
	f.Add([]byte(`{"url":"test"} trailing`))
	f.Add([]byte(`not json at all`))

	f.Fuzz(func(t *testing.T, data []byte) {
		req := httptest.NewRequest("POST", "/test", bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		type payload struct {
			URL string `json:"url"`
		}
		_, _ = DecodeJSONBody[payload](w, req)
	})
}

func FuzzValidateCorrelationID(f *testing.F) {
	f.Add("req-1234-abcd")
	f.Add("invalid!@#$%^&*()")
	f.Add("very-long-id-that-exceeds-the-sixty-four-character-limit-allowed-by-sanitization-policy")

	f.Fuzz(func(t *testing.T, input string) {
		_ = sanitizeRequestID(input)
	})
}
