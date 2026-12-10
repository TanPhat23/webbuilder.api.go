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

func TestResolveInternalSecretPrecedence(t *testing.T) {
	t.Setenv("SITE_AUTH_INTERNAL_SECRET", "")
	t.Setenv("PREVIEW_INTERNAL_SECRET", "  preview-fallback  ")
	if got := ResolveInternalSecret(); got != "preview-fallback" {
		t.Fatalf("fallback secret = %q, want preview-fallback", got)
	}

	t.Setenv("SITE_AUTH_INTERNAL_SECRET", "  primary-site-secret  ")
	if got := ResolveInternalSecret(); got != "primary-site-secret" {
		t.Fatalf("primary secret = %q, want primary-site-secret", got)
	}
}

func TestAssertionEdgeAndFailureCases(t *testing.T) {
	now := time.Unix(1700000000, 0)
	secret := "edge-case-secret"

	if _, err := SignAssertion(SiteVisitor{UserID: "u1", ProjectID: "p1"}, "", time.Minute, now); err == nil {
		t.Fatal("SignAssertion must reject empty secret")
	}
	if _, err := SignAssertion(SiteVisitor{UserID: "", ProjectID: "p1"}, secret, time.Minute, now); err == nil {
		t.Fatal("SignAssertion must reject empty userId")
	}
	if _, err := SignAssertion(SiteVisitor{UserID: "u1", ProjectID: ""}, secret, time.Minute, now); err == nil {
		t.Fatal("SignAssertion must reject empty projectId")
	}

	tokDefaultTTL, err := SignAssertion(SiteVisitor{UserID: "u1", ProjectID: "p1"}, secret, 0, now)
	if err != nil {
		t.Fatalf("SignAssertion default ttl failed: %v", err)
	}
	if _, ok := VerifyAssertion(tokDefaultTTL, "p1", secret, now.Add(59*time.Second)); !ok {
		t.Fatal("expected default 60s TTL to stay valid at +59s")
	}
	if _, ok := VerifyAssertion(tokDefaultTTL, "p1", secret, now.Add(61*time.Second)); ok {
		t.Fatal("expected default 60s TTL to expire at +61s")
	}

	tokTooFarFuture, err := SignAssertion(SiteVisitor{UserID: "u1", ProjectID: "p1"}, secret, (maxAssertionSkewSeconds+30)*time.Second, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := VerifyAssertion(tokTooFarFuture, "p1", secret, now); ok {
		t.Fatal("must reject assertion expiring further out than maxAssertionSkewSeconds")
	}

	for _, bad := range []string{
		"",
		"single-segment",
		"a.b.c",
		".sig",
		"payload.",
		"!!!invalid-base64!!!.sig",
	} {
		if _, ok := VerifyAssertion(bad, "p1", secret, now); ok {
			t.Fatalf("must reject malformed token %q", bad)
		}
	}
	if _, ok := VerifyAssertion(tokDefaultTTL, "", secret, now); ok {
		t.Fatal("must reject empty expectedProjectID")
	}
	if _, ok := VerifyAssertion(tokDefaultTTL, "p1", "   ", now); ok {
		t.Fatal("must reject blank secret")
	}
}

func TestHasAnyRoleEdgeCases(t *testing.T) {
	if HasAnyRole(nil, nil) {
		t.Fatal("nil visitor must fail empty allowed roles")
	}
	visitorNoRoles := &SiteVisitor{UserID: "u1", ProjectID: "p1"}
	if !HasAnyRole(visitorNoRoles, []string{"", "   "}) {
		t.Fatal("whitespace-only allowed roles must allow any authenticated visitor")
	}
	if HasAnyRole(visitorNoRoles, []string{"vip"}) {
		t.Fatal("visitor with no roles must fail required role")
	}
	visitorUpper := &SiteVisitor{UserID: "u1", ProjectID: "p1", Roles: []string{" VIP "}}
	if !HasAnyRole(visitorUpper, []string{"vip"}) {
		t.Fatal("HasAnyRole must compare roles case-insensitively after trimming")
	}
}

func TestVerifySupabaseTokenFailurePaths(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("apikey") != "sb_publishable_123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer unauthorized":
			w.WriteHeader(http.StatusUnauthorized)
		case "Bearer bad-json":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{not-json`))
		case "Bearer missing-id":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"email":"no-id@example.com"}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"u-9","role":"authenticated"}`))
		}
	}))
	defer srv.Close()

	cfg := &models.ProjectAuthConfig{
		Provider:        "supabase",
		SupabaseURL:     srv.URL,
		SupabaseAnonKey: "sb_publishable_123",
	}

	if _, err := VerifySupabaseToken(context.Background(), nil, "tok", "p1", srv.Client()); err == nil {
		t.Fatal("must reject nil auth config")
	}
	if _, err := VerifySupabaseToken(context.Background(), cfg, "   ", "p1", srv.Client()); err == nil {
		t.Fatal("must reject blank access token")
	}
	for _, tok := range []string{"unauthorized", "bad-json", "missing-id"} {
		if _, err := VerifySupabaseToken(context.Background(), cfg, tok, "p1", srv.Client()); err == nil {
			t.Fatalf("expected failure for %q", tok)
		}
	}
}
