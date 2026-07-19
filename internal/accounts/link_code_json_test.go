package accounts

import (
	"encoding/json"
	"testing"
	"time"
)

func TestIssuedTelegramLinkCodeJSONKeys(t *testing.T) {
	raw, err := json.Marshal(IssuedTelegramLinkCode{
		Code:      "ABCD-1234",
		ExpiresAt: time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if payload["code"] != "ABCD-1234" {
		t.Fatalf("code = %v, want ABCD-1234", payload["code"])
	}
	if _, ok := payload["expiresAt"]; !ok {
		t.Fatalf("missing expiresAt key in %s", raw)
	}
	if _, ok := payload["Code"]; ok {
		t.Fatalf("exported PascalCase Code leaked into JSON: %s", raw)
	}
}
