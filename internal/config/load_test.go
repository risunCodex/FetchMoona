package config

import "testing"

func TestLoadFromEnvDoesNotRequireDatabaseURL(t *testing.T) {
	t.Setenv("WEB_SHARED_SECRET", "test-secret")
	t.Setenv("DATABASE_URL", "")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv() error = %v", err)
	}
	if cfg.Usage.PostgresDSN != "" {
		t.Fatalf("PostgresDSN = %q, want empty", cfg.Usage.PostgresDSN)
	}
}
