package server

import (
	"strings"
	"testing"
)

func TestLoadHMACSecret(t *testing.T) {
	secret := strings.Repeat("ab", 32) // 64 hex chars = 32 bytes
	keyring, kid, err := loadHMACSecret(secret)
	if err != nil {
		t.Fatalf("loadHMACSecret() error = %v", err)
	}
	if kid != "active" {
		t.Fatalf("kid = %q, want %q", kid, "active")
	}
	if len(keyring) != 1 || string(keyring["active"]) != strings.Repeat("\xab", 32) {
		t.Fatalf("keyring = %#v, want single active key", keyring)
	}
}

func TestLoadHMACSecretRejectsInvalidHex(t *testing.T) {
	if _, _, err := loadHMACSecret("not-hex!"); err == nil {
		t.Fatal("loadHMACSecret() error = nil, want invalid hex rejection")
	}
}

func TestLoadHMACSecretRejectsShortSecret(t *testing.T) {
	if _, _, err := loadHMACSecret("aabbccdd"); err == nil {
		t.Fatal("loadHMACSecret() error = nil, want short secret rejection")
	}
}

func TestLoadHMACSecretEmptyReturnsNil(t *testing.T) {
	keyring, kid, err := loadHMACSecret("")
	if err != nil {
		t.Fatalf("loadHMACSecret(\"\") error = %v", err)
	}
	if keyring != nil || kid != "" {
		t.Fatalf("expected nil keyring and empty kid for empty input")
	}
}

func TestConfigValidateHMACSecret(t *testing.T) {
	secret := []byte(strings.Repeat("s", 32))
	valid := Config{Host: "127.0.0.1", HMACKeyring: map[string][]byte{"active": secret}, HMACActiveKID: "active"}
	if err := valid.validate(); err != nil {
		t.Fatalf("valid secret rejected: %v", err)
	}

	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "missing secret on reachable host", cfg: Config{Host: "0.0.0.0"}},
		{name: "short secret", cfg: Config{Host: "127.0.0.1", HMACKeyring: map[string][]byte{"active": []byte("short")}, HMACActiveKID: "active"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.validate(); err == nil {
				t.Fatal("validate() error = nil, want rejection")
			}
		})
	}
}
