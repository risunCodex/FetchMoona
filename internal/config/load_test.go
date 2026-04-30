package config

import "testing"

func TestLoadFromEnvDoesNotRequireDatabaseURL(t *testing.T) {
	t.Setenv("WEB_SHARED_SECRET", "0123456789abcdef0123456789abcdef")

	_, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv() error = %v", err)
	}
}
