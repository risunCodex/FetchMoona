package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type strictTestPayload struct {
	Name string `json:"name"`
	Age  int    `json:"age"`
}

func newStrictRequest(body string) *http.Request {
	if body == "" {
		return httptest.NewRequest(http.MethodPost, "/", nil)
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestDecodeJSONRequiresContentType(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"test"}`))
	rec := httptest.NewRecorder()

	_, err := DecodeJSONBody[strictTestPayload](rec, req)
	if err == nil {
		t.Fatal("expected content-type error")
	}
	de := AsDomain(err)
	if de == nil || de.Code != ErrorCodeInvalidContentType {
		t.Fatalf("error = %#v, want invalid_content_type", err)
	}
}

func TestDecodeJSONRejectsUnknownFields(t *testing.T) {
	req := newStrictRequest(`{"name":"test","age":25,"extra":"nope"}`)
	rec := httptest.NewRecorder()

	_, err := DecodeJSONBody[strictTestPayload](rec, req)
	if err == nil {
		t.Fatal("expected unknown-field error")
	}
	de := AsDomain(err)
	if de == nil || de.Code != ErrorCodeUnknownField {
		t.Fatalf("error = %#v, want unknown_field", err)
	}
}

func TestDecodeJSONRejectsMalformedBody(t *testing.T) {
	req := newStrictRequest(`{invalid json`)
	rec := httptest.NewRecorder()

	_, err := DecodeJSONBody[strictTestPayload](rec, req)
	if err == nil {
		t.Fatal("expected syntax error")
	}
	de := AsDomain(err)
	if de == nil || de.Code != ErrorCodeInvalidJSON {
		t.Fatalf("error = %#v, want invalid_json", err)
	}
}

func TestDecodeJSONRejectsMultipleValues(t *testing.T) {
	req := newStrictRequest(`{"name":"a","age":1}` + "\n" + `{"name":"b","age":2}`)
	rec := httptest.NewRecorder()

	_, err := DecodeJSONBody[strictTestPayload](rec, req)
	if err == nil {
		t.Fatal("expected multiple-values error")
	}
	de := AsDomain(err)
	if de == nil || de.Code != ErrorCodeMultipleValues {
		t.Fatalf("error = %#v, want multiple_values", err)
	}
}

func TestDecodeJSONRejectsTrailingData(t *testing.T) {
	req := newStrictRequest(`{"name":"a","age":1} trailing`)
	rec := httptest.NewRecorder()

	_, err := DecodeJSONBody[strictTestPayload](rec, req)
	if err == nil {
		t.Fatal("expected trailing-data error")
	}
	de := AsDomain(err)
	if de == nil || de.Code != ErrorCodeTrailingData {
		t.Fatalf("error = %#v, want trailing_data", err)
	}
}

func TestDecodeJSONBodyTooLarge(t *testing.T) {
	// 300 bytes exceeds the 256 KB strict bound? No—256 KB is large.
	// Use a tiny explicit option to test the limit path deterministically.
	payload := `{"name":"` + strings.Repeat("x", 1024) + `"}`
	req := newStrictRequest(payload)
	rec := httptest.NewRecorder()

	_, err := DecodeJSON[strictTestPayload](rec, req, DecodeOptions{MaxBytes: 100, RequireJSON: true})
	if err == nil {
		t.Fatal("expected body-too-large error")
	}
	de := AsDomain(err)
	if de == nil || de.Code != ErrorCodeRequestBodyTooLarge {
		t.Fatalf("error = %#v, want request_body_too_large", err)
	}
}

func TestDecodeJSONValid(t *testing.T) {
	req := newStrictRequest(`{"name":"test-user","age":30}`)
	rec := httptest.NewRecorder()

	out, err := DecodeJSONBody[strictTestPayload](rec, req)
	if err != nil {
		t.Fatalf("unexpected decode error: %v", err)
	}
	if out.Name != "test-user" || out.Age != 30 {
		t.Fatalf("payload = %#v, want name=test-user age=30", out)
	}
}

func TestDecodeJSONEmptyBodyWhenOptional(t *testing.T) {
	req := newStrictRequest(``)
	rec := httptest.NewRecorder()

	out, err := DecodeJSON[strictTestPayload](rec, req, OptionalJSON)
	if err != nil {
		t.Fatalf("unexpected decode error: %v", err)
	}
	if out.Name != "" {
		t.Fatalf("payload = %#v, want zero value", out)
	}
}
