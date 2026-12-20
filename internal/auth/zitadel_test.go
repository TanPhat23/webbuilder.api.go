package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
)

func rsaJWK(kid string, pub *rsa.PublicKey, use string) jwkEntry {
	return jwkEntry{
		Kty: "RSA",
		Use: use,
		Alg: "RS256",
		Kid: kid,
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}
}

func ecJWK(kid string, pub *ecdsa.PublicKey) jwkEntry {
	return jwkEntry{
		Kty: "EC",
		Use: "sig",
		Alg: "ES256",
		Kid: kid,
		Crv: "P-256",
		X:   base64.RawURLEncoding.EncodeToString(pub.X.Bytes()),
		Y:   base64.RawURLEncoding.EncodeToString(pub.Y.Bytes()),
	}
}

func edJWK(kid string, pub ed25519.PublicKey) jwkEntry {
	return jwkEntry{
		Kty: "OKP",
		Use: "sig",
		Alg: "EdDSA",
		Kid: kid,
		Crv: "Ed25519",
		X:   base64.RawURLEncoding.EncodeToString(pub),
	}
}

func signToken(t *testing.T, method jwt.SigningMethod, kid string, key any, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(method, claims)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("SignedString: %v", err)
	}
	return signed
}

func TestConfigAndValidateAuthEnv(t *testing.T) {
	t.Setenv("ZITADEL_ISSUER", "https://auth.example.com/")
	t.Setenv("ZITADEL_AUDIENCE", " proj-1 , client-1, proj-1 ")
	t.Setenv("ZITADEL_JWKS_URL", "")
	t.Setenv("ZITADEL_USERINFO_URL", "")

	cfg, err := LoadConfigFromEnv()
	if err != nil {
		t.Fatalf("LoadConfigFromEnv: %v", err)
	}
	if cfg.Issuer != "https://auth.example.com" {
		t.Fatalf("Issuer = %q", cfg.Issuer)
	}
	if cfg.JWKSURL != "https://auth.example.com/oauth/v2/keys" {
		t.Fatalf("JWKSURL = %q", cfg.JWKSURL)
	}
	if cfg.UserInfoURL != "https://auth.example.com/oidc/v1/userinfo" {
		t.Fatalf("UserInfoURL = %q", cfg.UserInfoURL)
	}
	if len(cfg.Audiences) != 2 || cfg.Audiences[0] != "proj-1" || cfg.Audiences[1] != "client-1" {
		t.Fatalf("Audiences = %v", cfg.Audiences)
	}

	// Production requires issuer, audience, and https.
	t.Setenv("TEST_AUTH_BYPASS", "false")
	t.Setenv("ENV", "production")
	if err := ValidateAuthEnv(); err != nil {
		t.Fatalf("valid prod config rejected: %v", err)
	}
	t.Setenv("ZITADEL_ISSUER", "http://auth.example.com")
	if err := ValidateAuthEnv(); err == nil {
		t.Fatal("expected http issuer in production to be rejected")
	}
	t.Setenv("ZITADEL_ISSUER", "https://auth.example.com")
	t.Setenv("ZITADEL_AUDIENCE", "")
	if err := ValidateAuthEnv(); err == nil {
		t.Fatal("expected empty ZITADEL_AUDIENCE in production to be rejected")
	}
	t.Setenv("ZITADEL_ISSUER", "")
	t.Setenv("ZITADEL_AUDIENCE", "proj-1")
	if err := ValidateAuthEnv(); err == nil {
		t.Fatal("expected empty ZITADEL_ISSUER in staging/prod to be rejected")
	}

	// TEST_AUTH_BYPASS allowed only in test/local/development.
	t.Setenv("TEST_AUTH_BYPASS", "true")
	for _, allowed := range []string{"test", "local", "development"} {
		t.Setenv("ENV", allowed)
		if err := ValidateAuthEnv(); err != nil {
			t.Fatalf("ENV=%q should allow TEST_AUTH_BYPASS: %v", allowed, err)
		}
		if !IsTestBypassAllowed() {
			t.Fatalf("IsTestBypassAllowed should be true for ENV=%q", allowed)
		}
	}
	for _, denied := range []string{"", "staging", "prod", "production"} {
		t.Setenv("ENV", denied)
		if err := ValidateAuthEnv(); err == nil {
			t.Fatalf("ENV=%q should reject TEST_AUTH_BYPASS", denied)
		}
		if IsTestBypassAllowed() {
			t.Fatalf("IsTestBypassAllowed should be false for ENV=%q", denied)
		}
	}

	// RAILWAY_ENVIRONMENT and RAILWAY_ENVIRONMENT_NAME also trigger prod/staging guards.
	t.Setenv("ENV", "development")
	t.Setenv("TEST_AUTH_BYPASS", "true")
	for _, rKey := range []string{"RAILWAY_ENVIRONMENT", "RAILWAY_ENVIRONMENT_NAME"} {
		t.Setenv(rKey, "production")
		if !IsProdEnv() {
			t.Fatalf("%s=production should make IsProdEnv() true", rKey)
		}
		if err := ValidateAuthEnv(); err == nil {
			t.Fatalf("%s=production should reject TEST_AUTH_BYPASS even with ENV=development", rKey)
		}
		if IsTestBypassAllowed() {
			t.Fatalf("%s=production should disable IsTestBypassAllowed()", rKey)
		}
		t.Setenv(rKey, "")
	}
}

func TestZitadelVerifier_AlgorithmsAndClaims(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherRSA, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	jwks := jwkDocument{Keys: []jwkEntry{
		rsaJWK("rsa-1", &rsaKey.PublicKey, "sig"),
		rsaJWK("rsa-enc", &otherRSA.PublicKey, "enc"),
		ecJWK("ec-1", &ecKey.PublicKey),
		edJWK("ed-1", edPub),
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	v, err := NewZitadelVerifier(Config{
		Issuer:    "https://auth.example.com",
		Audiences: []string{"proj-123", "client-abc"},
		JWKSURL:   srv.URL,
	}, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}

	baseClaims := func() jwt.MapClaims {
		return jwt.MapClaims{
			"iss":            "https://auth.example.com",
			"sub":            "zitadel-sub-1",
			"aud":            "client-abc",
			"exp":            now.Add(5 * time.Minute).Unix(),
			"email":          "alice@example.com",
			"email_verified": true,
		}
	}

	// RS256 valid with string aud.
	c, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, baseClaims()))
	if err != nil {
		t.Fatalf("RS256 failed: %v", err)
	}
	if c.Subject != "zitadel-sub-1" || c.Email != "alice@example.com" || !c.HasEmailVerified || !c.EmailVerified {
		t.Fatalf("unexpected claims: %+v", c)
	}

	// ES256 valid with array aud.
	ecClaims := baseClaims()
	ecClaims["aud"] = []string{"other", "proj-123"}
	delete(ecClaims, "email_verified")
	c, err = v.Verify(context.Background(), signToken(t, jwt.SigningMethodES256, "ec-1", ecKey, ecClaims))
	if err != nil {
		t.Fatalf("ES256 failed: %v", err)
	}
	if c.HasEmailVerified {
		t.Fatalf("expected HasEmailVerified=false when claim omitted")
	}

	// EdDSA valid.
	if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodEdDSA, "ed-1", edPriv, baseClaims())); err != nil {
		t.Fatalf("EdDSA failed: %v", err)
	}

	// Rejects alg: none and HS256.
	noneTok := signToken(t, jwt.SigningMethodNone, "", jwt.UnsafeAllowNoneSignatureType, baseClaims())
	if _, err := v.Verify(context.Background(), noneTok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected alg:none rejection, got %v", err)
	}
	hsTok := signToken(t, jwt.SigningMethodHS256, "rsa-1", []byte("secret"), baseClaims())
	if _, err := v.Verify(context.Background(), hsTok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected HS256 rejection, got %v", err)
	}

	// Rejects wrong signature, enc-only key, wrong alg for key type.
	if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "rsa-1", otherRSA, baseClaims())); err == nil {
		t.Fatal("expected bad signature rejection")
	}
	if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "rsa-enc", otherRSA, baseClaims())); err == nil {
		t.Fatal("expected enc-only key rejection")
	}
	if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "ec-1", rsaKey, baseClaims())); err == nil {
		t.Fatal("expected mismatched key type rejection")
	}

	// Rejects wrong iss, bad aud, missing sub, missing exp, expired > 30s, future nbf > 30s.
	cases := map[string]func(jwt.MapClaims){
		"wrong iss":   func(m jwt.MapClaims) { m["iss"] = "https://evil.example.com" },
		"wrong aud":   func(m jwt.MapClaims) { m["aud"] = "wrong" },
		"missing aud": func(m jwt.MapClaims) { delete(m, "aud") },
		"missing sub": func(m jwt.MapClaims) { delete(m, "sub") },
		"missing exp": func(m jwt.MapClaims) { delete(m, "exp") },
		"expired":     func(m jwt.MapClaims) { m["exp"] = now.Add(-31 * time.Second).Unix() },
		"future nbf":  func(m jwt.MapClaims) { m["nbf"] = now.Add(31 * time.Second).Unix() },
	}
	for name, mutate := range cases {
		cl := baseClaims()
		mutate(cl)
		if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, cl)); err == nil {
			t.Fatalf("%s: expected rejection", name)
		}
	}

	// Accepts exp within 30s clock skew leeway.
	skewClaims := baseClaims()
	skewClaims["exp"] = now.Add(-15 * time.Second).Unix()
	if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, skewClaims)); err != nil {
		t.Fatalf("expected 15s skew within leeway to pass: %v", err)
	}

	// Fail closed if audience allowlist is empty.
	noAudV, err := NewZitadelVerifier(Config{Issuer: "https://auth.example.com", JWKSURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noAudV.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "rsa-1", rsaKey, baseClaims())); err == nil {
		t.Fatal("expected empty audience allowlist to fail closed")
	}
}

func TestZitadelVerifier_KeyRotationAndRateLimit(t *testing.T) {
	key1, _ := rsa.GenerateKey(rand.Reader, 2048)
	key2, _ := rsa.GenerateKey(rand.Reader, 2048)

	var rotated atomic.Bool
	var fetches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		keys := []jwkEntry{rsaJWK("k1", &key1.PublicKey, "sig")}
		if rotated.Load() {
			keys = append(keys, rsaJWK("k2", &key2.PublicKey, "sig"))
		}
		_ = json.NewEncoder(w).Encode(jwkDocument{Keys: keys})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	v, err := NewZitadelVerifier(Config{
		Issuer:    "https://auth.example.com",
		Audiences: []string{"proj-1"},
		JWKSURL:   srv.URL,
	},
		WithClock(func() time.Time { return now }),
		WithMinRefreshInterval(10*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}

	claims := jwt.MapClaims{
		"iss": "https://auth.example.com",
		"sub": "u1",
		"aud": "proj-1",
		"exp": now.Add(5 * time.Minute).Unix(),
	}
	// Initial fetch loads k1.
	if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "k1", key1, claims)); err != nil {
		t.Fatal(err)
	}
	if fetches.Load() != 1 {
		t.Fatalf("fetches = %d, want 1", fetches.Load())
	}

	// Unknown kid within cooldown does NOT trigger another fetch.
	rotated.Store(true)
	if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "k2", key2, claims)); err == nil {
		t.Fatal("expected rate-limited unknown kid to fail within cooldown")
	}
	if fetches.Load() != 1 {
		t.Fatalf("fetches = %d, want 1 (rate limited)", fetches.Load())
	}

	// After cooldown elapses, unknown kid refreshes JWKS and succeeds.
	now = now.Add(11 * time.Second)
	if _, err := v.Verify(context.Background(), signToken(t, jwt.SigningMethodRS256, "k2", key2, claims)); err != nil {
		t.Fatalf("expected rotated key k2 to verify after cooldown: %v", err)
	}
	if fetches.Load() != 2 {
		t.Fatalf("fetches = %d, want 2", fetches.Load())
	}
}

func TestUserInfoClient_CachingAndValidation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.Header.Get("Authorization") {
		case "Bearer good-tok":
			_ = json.NewEncoder(w).Encode(UserInfo{
				Subject:       "sub-1",
				Email:         "alice@example.com",
				EmailVerified: true,
				GivenName:     "Alice",
			})
		case "Bearer bad-sub":
			_ = json.NewEncoder(w).Encode(UserInfo{Subject: "other-sub", Email: "x@y.z"})
		case "Bearer bad-bool":
			_, _ = w.Write([]byte(`{"sub":"sub-1","email":"a@b.c","email_verified":"true"}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	client1 := NewUserInfoClient(srv.URL, rdb, nil)
	client2 := NewUserInfoClient(srv.URL, rdb, nil)
	exp := time.Now().Add(10 * time.Minute)

	info, err := client1.Fetch(context.Background(), "good-tok", "sub-1", exp)
	if err != nil || info.Email != "alice@example.com" || !info.EmailVerified {
		t.Fatalf("first fetch: info=%+v err=%v", info, err)
	}
	info2, err := client2.Fetch(context.Background(), "good-tok", "sub-1", exp)
	if err != nil || info2.Email != "alice@example.com" {
		t.Fatalf("cached fetch: info=%+v err=%v", info2, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (Redis cache hit)", calls.Load())
	}

	// Subject mismatch, string email_verified, and non-200 all fail.
	if _, err := client1.Fetch(context.Background(), "bad-sub", "sub-1", exp); !errors.Is(err, ErrUserInfoUnavailable) {
		t.Fatalf("expected subject mismatch error, got %v", err)
	}
	if _, err := client1.Fetch(context.Background(), "bad-bool", "sub-1", exp); !errors.Is(err, ErrUserInfoUnavailable) {
		t.Fatalf("expected strict boolean error, got %v", err)
	}
	if _, err := client1.Fetch(context.Background(), "unauth", "sub-1", exp); !errors.Is(err, ErrUserInfoUnavailable) {
		t.Fatalf("expected 401 error, got %v", err)
	}

	// Expired token (within clock-skew leeway, rem <= 0) must NOT be cached for 5m.
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	skewClient := NewUserInfoClient(srv.URL, rdb, nil)
	skewClient.now = func() time.Time { return now }
	for _, expiredAt := range []time.Time{now, now.Add(-5 * time.Second)} {
		if got := skewClient.effectiveTTL(expiredAt); got != 0 {
			t.Fatalf("effectiveTTL(%v) = %v, want 0", expiredAt, got)
		}
	}

	mrFresh := miniredis.RunT(t)
	rdbFresh := redis.NewClient(&redis.Options{Addr: mrFresh.Addr()})
	defer rdbFresh.Close()
	freshClient := NewUserInfoClient(srv.URL, rdbFresh, nil)
	freshClient.now = func() time.Time { return now }
	startCalls := calls.Load()
	for i := 0; i < 2; i++ {
		if _, err := freshClient.Fetch(context.Background(), "good-tok", "sub-1", now.Add(-10*time.Second)); err != nil {
			t.Fatalf("skew fetch %d: %v", i, err)
		}
	}
	if got := calls.Load() - startCalls; got != 2 {
		t.Fatalf("expired-token fetches made %d HTTP calls, want 2 (must not cache)", got)
	}
	if keys := mrFresh.Keys(); len(keys) != 0 {
		t.Fatalf("expected 0 Redis cache keys for expired token, got %v", keys)
	}
}
