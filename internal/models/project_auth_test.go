package models

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

func makeFakeJWT(role string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"role":"` + role + `","iss":"supabase"}`))
	return header + "." + payload + ".sig"
}

func TestValidateProjectAuthConfig(t *testing.T) {
	anonJWT := makeFakeJWT("anon")
	serviceJWT := makeFakeJWT("service_role")

	t.Run("accepts valid supabase config and normalizes defaults", func(t *testing.T) {
		raw := json.RawMessage(`{"provider":"supabase","supabaseUrl":"https://AbCd1234.supabase.co/","supabaseAnonKey":"` + anonJWT + `"}`)
		got, err := ValidateProjectAuthConfig(raw)
		if err != nil || got == nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var cfg ProjectAuthConfig
		if err := json.Unmarshal(*got, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.SupabaseURL != "https://abcd1234.supabase.co" || cfg.LoginPath != "/login" || cfg.AfterLoginPath != "/" || cfg.ResetPasswordPath != "/reset-password" {
			t.Fatalf("unexpected normalized config: %+v", cfg)
		}
	})

	t.Run("null clears auth config", func(t *testing.T) {
		got, err := ValidateProjectAuthConfig(json.RawMessage(`null`))
		if err != nil || got != nil {
			t.Fatalf("got=%v err=%v, want nil, nil", got, err)
		}
	})

	cases := map[string]string{
		"non-https":          `{"provider":"supabase","supabaseUrl":"http://demo.supabase.co","supabaseAnonKey":"sb_publishable_123"}`,
		"ssrf localhost":     `{"provider":"supabase","supabaseUrl":"https://localhost","supabaseAnonKey":"sb_publishable_123"}`,
		"ssrf metadata ip":   `{"provider":"supabase","supabaseUrl":"https://169.254.169.254","supabaseAnonKey":"sb_publishable_123"}`,
		"ssrf arbitrary":     `{"provider":"supabase","supabaseUrl":"https://evil.example.com","supabaseAnonKey":"sb_publishable_123"}`,
		"port rejected":      `{"provider":"supabase","supabaseUrl":"https://demo.supabase.co:8443","supabaseAnonKey":"sb_publishable_123"}`,
		"path rejected":      `{"provider":"supabase","supabaseUrl":"https://demo.supabase.co/extra","supabaseAnonKey":"sb_publishable_123"}`,
		"sb_secret rejected": `{"provider":"supabase","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"sb_secret_abc123"}`,
		"service_role jwt":   `{"provider":"supabase","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"` + serviceJWT + `"}`,
		"open redirect":        `{"provider":"supabase","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"sb_publishable_123","loginPath":"//evil.com"}`,
		"reset open redirect":  `{"provider":"supabase","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"sb_publishable_123","resetPasswordPath":"//evil.com"}`,
		"bad oauth provider":   `{"provider":"supabase","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"sb_publishable_123","oauthProviders":["google","myspace"]}`,
		"unknown provider":     `{"provider":"custom","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"sb_publishable_123"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ValidateProjectAuthConfig(json.RawMessage(body)); err == nil {
				t.Fatalf("expected %s to be rejected", name)
			}
		})
	}

	t.Run("normalizes and deduplicates oauthProviders and roles", func(t *testing.T) {
		raw := json.RawMessage(`{"provider":"supabase","supabaseUrl":"https://demo.supabase.co","supabaseAnonKey":"` + anonJWT + `","oauthProviders":["Google","github","google"]}`)
		got, err := ValidateProjectAuthConfig(raw)
		if err != nil || got == nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var cfg ProjectAuthConfig
		if err := json.Unmarshal(*got, &cfg); err != nil {
			t.Fatal(err)
		}
		if len(cfg.OAuthProviders) != 2 || cfg.OAuthProviders[0] != "google" || cfg.OAuthProviders[1] != "github" {
			t.Fatalf("unexpected oauthProviders: %v", cfg.OAuthProviders)
		}

		roles, err := NormalizeAllowedRoles([]string{" Admin ", "VIP", "admin", ""})
		if err != nil {
			t.Fatalf("NormalizeAllowedRoles failed: %v", err)
		}
		if len(roles) != 2 || roles[0] != "admin" || roles[1] != "vip" {
			t.Fatalf("unexpected roles: %v", roles)
		}
		if _, err := NormalizeAllowedRoles([]string{"bad role!"}); err == nil {
			t.Fatal("expected invalid role characters to be rejected")
		}
	})
}
