package siteauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"my-go-app/internal/models"
)

func TestAssertionSignAndVerify(t *testing.T) {
	now := time.Unix(1700000000, 0)
	secret := "super-secret-signing-key"
	visitor := SiteVisitor{
		UserID:    "user-123",
		ProjectID: "proj-1",
		Roles:     []string{"VIP", "member", "vip"},
	}

	token, err := SignAssertion(visitor, secret, 60*time.Second, now)
	if err != nil {
		t.Fatalf("SignAssertion failed: %v", err)
	}

	got, ok := VerifyAssertion(token, "proj-1", secret, now.Add(30*time.Second))
	if !ok || got == nil {
		t.Fatal("expected assertion to verify")
	}
	if got.UserID != "user-123" || len(got.Roles) != 2 || got.Roles[0] != "vip" {
		t.Fatalf("unexpected visitor: %+v", got)
	}

	if _, ok := VerifyAssertion(token, "proj-other", secret, now.Add(30*time.Second)); ok {
		t.Fatal("must reject mismatched projectId")
	}
	if _, ok := VerifyAssertion(token, "proj-1", "wrong-secret", now.Add(30*time.Second)); ok {
		t.Fatal("must reject wrong secret")
	}
	if _, ok := VerifyAssertion(token, "proj-1", secret, now.Add(120*time.Second)); ok {
		t.Fatal("must reject expired assertion")
	}
}

func TestVerifySupabaseTokenIgnoresUserMetadataRoles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/v1/user" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer valid-jwt" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":   "sb-user-1",
			"role": "authenticated",
			"app_metadata": map[string]any{
				"role":  "member",
				"roles": []string{"vip"},
			},
			"user_metadata": map[string]any{
				"role": "admin", // Must NOT be trusted!
			},
		})
	}))
	defer srv.Close()

	cfg := &models.ProjectAuthConfig{
		Provider:        "supabase",
		SupabaseURL:     srv.URL,
		SupabaseAnonKey: "sb_publishable_123",
	}

	visitor, err := VerifySupabaseToken(context.Background(), cfg, "valid-jwt", "proj-1", srv.Client())
	if err != nil {
		t.Fatalf("VerifySupabaseToken failed: %v", err)
	}
	if HasAnyRole(visitor, []string{"admin"}) {
		t.Fatal("must not trust user_metadata.role for authorization")
	}
	if !HasAnyRole(visitor, []string{"vip"}) || !HasAnyRole(visitor, []string{"member"}) {
		t.Fatalf("expected app_metadata roles to be extracted, got %v", visitor.Roles)
	}
}
