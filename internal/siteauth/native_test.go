package siteauth

import (
	"testing"
	"time"
)

func TestNativeTokenSignAndVerify(t *testing.T) {
	now := time.Unix(1700000000, 0)
	secret := "test-native-secret"
	tok, err := SignNativeToken(
		SiteVisitor{UserID: "user-1", ProjectID: "proj-1", Roles: []string{"Admin", "customer"}},
		"Admin@Example.com",
		"Alice",
		2,
		secret,
		time.Hour,
		now,
	)
	if err != nil {
		t.Fatalf("SignNativeToken failed: %v", err)
	}

	claims, ok := VerifyNativeToken(tok, "proj-1", secret, now.Add(5*time.Minute))
	if !ok {
		t.Fatal("expected token to verify")
	}
	if claims.UserID != "user-1" || claims.Email != "admin@example.com" || claims.Name != "Alice" || claims.TokenVersion != 2 {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if len(claims.Roles) != 2 || claims.Roles[0] != "admin" {
		t.Fatalf("unexpected roles: %+v", claims.Roles)
	}

	if _, ok := VerifyNativeToken(tok, "proj-2", secret, now); ok {
		t.Fatal("expected project mismatch to fail")
	}
	if _, ok := VerifyNativeToken(tok, "proj-1", "wrong-secret", now); ok {
		t.Fatal("expected wrong secret to fail")
	}
	if _, ok := VerifyNativeToken(tok, "proj-1", secret, now.Add(2*time.Hour)); ok {
		t.Fatal("expected expired token to fail")
	}
}
