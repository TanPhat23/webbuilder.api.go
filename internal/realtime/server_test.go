package realtime

import (
	"testing"

	"my-go-app/internal/realtime/config"
)

func TestValidateRuntimeConfig_DevModeGuards(t *testing.T) {
	t.Setenv("ENV", "")
	if err := validateRuntimeConfig(&config.Config{DevMode: true}); err != nil {
		t.Fatalf("dev mode with empty ENV must be allowed: %v", err)
	}

	for _, env := range []string{"production", "PRODUCTION", "prod", "staging"} {
		t.Setenv("ENV", env)
		if err := validateRuntimeConfig(&config.Config{DevMode: true}); err == nil {
			t.Fatalf("dev mode must be rejected when ENV=%q", env)
		}
	}

	t.Setenv("ENV", "")
	for _, rKey := range []string{"RAILWAY_ENVIRONMENT", "RAILWAY_ENVIRONMENT_NAME"} {
		t.Setenv(rKey, "production")
		if err := validateRuntimeConfig(&config.Config{DevMode: true}); err == nil {
			t.Fatalf("dev mode must be rejected when %s=production", rKey)
		}
		t.Setenv(rKey, "")
	}

	t.Setenv("ENV", "production")
	if err := validateRuntimeConfig(&config.Config{DevMode: false}); err != nil {
		t.Fatalf("non-dev mode in production must be allowed: %v", err)
	}
}
