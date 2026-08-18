package server

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestLoadHMACKeyring(t *testing.T) {
	secret := strings.Repeat("s", 32)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(secret))
	keyring, err := loadHMACKeyring(`{"active":"` + encoded + `","previous":"` + encoded + `"}`)
	if err != nil {
		t.Fatalf("loadHMACKeyring() error = %v", err)
	}
	if len(keyring) != 2 || string(keyring["active"]) != secret {
		t.Fatalf("keyring = %#v, want active and previous decoded secrets", keyring)
	}
}

func TestLoadHMACKeyringRejectsMalformedEncoding(t *testing.T) {
	if _, err := loadHMACKeyring(`{"active":"not base64?"}`); err == nil {
		t.Fatal("loadHMACKeyring() error = nil, want malformed base64url rejection")
	}
}

func TestConfigValidateHMACKeyring(t *testing.T) {
	secret := []byte(strings.Repeat("s", 32))
	valid := Config{Host: "127.0.0.1", HMACKeyring: map[string][]byte{"active": secret}, HMACActiveKID: "active"}
	if err := valid.validate(); err != nil {
		t.Fatalf("valid keyring rejected: %v", err)
	}

	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "missing keyring on reachable host", cfg: Config{Host: "0.0.0.0"}},
		{name: "active KID missing", cfg: Config{Host: "127.0.0.1", HMACKeyring: map[string][]byte{"previous": secret}, HMACActiveKID: "active"}},
		{name: "short secret", cfg: Config{Host: "127.0.0.1", HMACKeyring: map[string][]byte{"active": []byte("short")}, HMACActiveKID: "active"}},
		{name: "too many keys", cfg: Config{Host: "127.0.0.1", HMACKeyring: map[string][]byte{"active": secret, "previous": secret, "older": secret}, HMACActiveKID: "active"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.validate(); err == nil {
				t.Fatal("validate() error = nil, want rejection")
			}
		})
	}
}
