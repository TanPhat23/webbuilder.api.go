package siteauthmod

import (
	"strings"
	"testing"
	"time"
)

func TestAuthRateLimiterEnforcesWindow(t *testing.T) {
	limiter := newAuthRateLimiter()
	now := time.Unix(1700000000, 0)
	for i := 0; i < rateLimitMaxReqs; i++ {
		if !limiter.allow("1.2.3.4|proj-1|login", now) {
			t.Fatalf("expected request %d to be allowed", i+1)
		}
	}
	if limiter.allow("1.2.3.4|proj-1|login", now) {
		t.Fatal("expected request over rateLimitMaxReqs to be rejected")
	}
	// Different project or IP is unaffected
	if !limiter.allow("1.2.3.4|proj-2|login", now) {
		t.Fatal("expected different project to be allowed")
	}
	// Allowed again after window expires
	if !limiter.allow("1.2.3.4|proj-1|login", now.Add(rateLimitWindow+time.Second)) {
		t.Fatal("expected request after window expiry to be allowed")
	}
}

func TestValidatePasswordBounds(t *testing.T) {
	if msg := validatePassword("12345"); msg == "" {
		t.Fatal("expected short password to be rejected")
	}
	if msg := validatePassword("validPass123"); msg != "" {
		t.Fatalf("expected valid password, got %q", msg)
	}
	if msg := validatePassword(strings.Repeat("a", maxPasswordBytes+1)); msg == "" {
		t.Fatal("expected >72-byte password to be rejected")
	}
}

func TestEscapeLikePattern(t *testing.T) {
	got := escapeLikePattern(`100%_admin\user`)
	if got != `100\%\_admin\\user` {
		t.Fatalf("unexpected escaped pattern: %q", got)
	}
}

func TestNormalizeRoles(t *testing.T) {
	roles, err := normalizeRoles([]string{" Admin ", "STAFF", "admin", ""}, []string{"customer"})
	if err != nil || len(roles) != 2 || roles[0] != "admin" || roles[1] != "staff" {
		t.Fatalf("unexpected roles: %+v err=%v", roles, err)
	}
	fallback, err := normalizeRoles(nil, []string{"customer"})
	if err != nil || len(fallback) != 1 || fallback[0] != "customer" {
		t.Fatalf("unexpected fallback: %+v err=%v", fallback, err)
	}
	if _, err := normalizeRoles([]string{"bad role!"}, []string{"customer"}); err == nil {
		t.Fatal("expected invalid role error")
	}
}
