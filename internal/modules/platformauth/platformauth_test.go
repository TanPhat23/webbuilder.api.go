package platformauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func TestEncryptDecryptAndChunking(t *testing.T) {
	secret := []byte(testSecret)
	in := SessionPayload{
		SessionID:    "sess-1",
		AccessToken:  strings.Repeat("a", 5000),
		RefreshToken: "ref-1",
		ExpiresAt:    time.Now().Add(time.Hour).UnixMilli(),
		User:         AuthUser{ID: "u-1", Email: "a@example.com"},
	}

	enc, err := EncryptPayload(in, secret)
	if err != nil {
		t.Fatalf("EncryptPayload failed: %v", err)
	}
	chunks := splitChunks(enc)
	if len(chunks) < 2 {
		t.Fatalf("expected multi-chunk payload, got %d chunk(s)", len(chunks))
	}

	var out SessionPayload
	if !DecryptPayload(strings.Join(chunks, ""), secret, &out) {
		t.Fatal("DecryptPayload returned false for valid token")
	}
	if out.SessionID != in.SessionID || out.AccessToken != in.AccessToken || out.User.Email != in.User.Email {
		t.Fatalf("round-trip mismatch: got %+v", out)
	}

	// Tampered ciphertext must fail.
	tampered := enc[:len(enc)-2] + "ZZ"
	if DecryptPayload(tampered, secret, &out) {
		t.Fatal("DecryptPayload accepted tampered token")
	}
	// Wrong secret must fail.
	if DecryptPayload(enc, []byte("fedcba9876543210fedcba9876543210"), &out) {
		t.Fatal("DecryptPayload accepted wrong secret")
	}
}

func TestValidateSafeRedirectAndURLGuards(t *testing.T) {
	cases := map[string]string{
		"/dashboard":          "/dashboard",
		"/editor/123?tab=css": "/editor/123?tab=css",
		"//evil.com":          "/",
		"/\\evil.com":         "/",
		"/%2fevil.com":        "/",
		"/%5cevil.com":        "/",
		"https://evil.com":    "/",
		"/ok\nHeader: bad":    "/",
		"":                    "/",
	}
	for input, want := range cases {
		if got := ValidateSafeRedirect(input); got != want {
			t.Errorf("ValidateSafeRedirect(%q) = %q, want %q", input, got, want)
		}
	}

	if !IsAllowedCallbackURL("https://editor.example.com/api/auth/callback?code=1", "https://editor.example.com", "https://auth.example.com") {
		t.Error("expected editor callback origin to be allowed")
	}
	if !IsAllowedCallbackURL("https://auth.example.com/oauth/v2/authorize/callback?x=1", "https://editor.example.com", "https://auth.example.com") {
		t.Error("expected issuer callback origin to be allowed")
	}
	if IsAllowedCallbackURL("https://evil.example.com/api/auth/callback", "https://editor.example.com", "https://auth.example.com") {
		t.Error("expected untrusted callback origin to be rejected")
	}
	if !IsSafeExternalAuthURL("https://accounts.google.com/o/oauth2/v2/auth") {
		t.Error("expected https external URL to be allowed")
	}
	if !IsSafeExternalAuthURL("http://localhost:9000/auth") {
		t.Error("expected localhost http URL to be allowed")
	}
	if IsSafeExternalAuthURL("http://accounts.google.com/o/oauth2/v2/auth") {
		t.Error("expected non-loopback http URL to be rejected")
	}
	if IsSafeExternalAuthURL("javascript:alert(1)") {
		t.Error("expected javascript URL to be rejected")
	}
}

func TestValidatePassword(t *testing.T) {
	if _, ok := ValidatePassword("Str0ng!Pass"); !ok {
		t.Error("expected strong password to pass")
	}
	for _, bad := range []string{"short1!", "alllowercase1!", "ALLUPPERCASE1!", "NoDigitsHere!", "NoSymbols123", strings.Repeat("Aa1!", 20)} {
		if _, ok := ValidatePassword(bad); ok {
			t.Errorf("expected weak password %q to fail", bad)
		}
	}
}

func TestLoginClient_Flows(t *testing.T) {
	var linkCalled bool
	var createdUserCalled bool
	var resetSent bool
	autoLinking := "AUTO_LINKING_OPTION_EMAIL"
	emailVerified := true
	intentUserID := ""

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v2/settings/login/idps"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"identityProviders": []map[string]any{
					{
						"id":   "idp-google",
						"name": "Google",
						"type": "IDENTITY_PROVIDER_TYPE_GOOGLE",
						"options": map[string]any{
							"isLinkingAllowed":  true,
							"isCreationAllowed": true,
							"isAutoCreation":    true,
							"autoLinking":       autoLinking,
						},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/sessions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			checks, _ := body["checks"].(map[string]any)
			if pw, ok := checks["password"].(map[string]any); ok && pw["password"] == "bad" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "invalid credentials"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sessionId":    "sess-123",
				"sessionToken": "tok-123",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v2/sessions/sess-123":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session": map[string]any{
					"id":      "sess-123",
					"factors": map[string]any{"user": map[string]any{"id": "z-user-1"}},
				},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v2/sessions/sess-123":
			_ = json.NewEncoder(w).Encode(map[string]any{"sessionToken": "tok-456"})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/oidc/auth_requests/req-mfa":
			w.WriteHeader(http.StatusPreconditionFailed)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "MFA second factor required"})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/oidc/auth_requests/req-ok":
			_ = json.NewEncoder(w).Encode(map[string]any{"callbackUrl": "https://editor.example.com/api/auth/callback?code=abc"})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/oidc/auth_requests/req-evil":
			_ = json.NewEncoder(w).Encode(map[string]any{"callbackUrl": "https://evil.example.com/phish"})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/idp_intents/intent-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"userId": intentUserID,
				"idpInformation": map[string]any{
					"idpId":    "idp-google",
					"userId":   "g-sub-1",
					"userName": "alice@example.com",
					"rawInformation": map[string]any{
						"email":          "alice@example.com",
						"email_verified": emailVerified,
					},
				},
				"addHumanUser": map[string]any{
					"profile": map[string]any{"givenName": "Alice", "familyName": "Lee"},
					"email":   map[string]any{"email": "alice@example.com", "isVerified": emailVerified},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/users":
			var q map[string]any
			_ = json.NewDecoder(r.Body).Decode(&q)
			queries, _ := q["queries"].([]any)
			first, _ := queries[0].(map[string]any)
			eq, _ := first["emailQuery"].(map[string]any)
			if eq["email"] == "missing@example.com" {
				_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": []any{
					map[string]any{"userId": "z-existing-1", "human": map[string]any{"email": map[string]any{"isVerified": true}}},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/users/z-existing-1/links":
			linkCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/users/z-existing-1/password_reset":
			resetSent = true
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/users/human":
			createdUserCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{"userId": "z-new-1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := Config{
		Issuer:            srv.URL,
		ClientID:          "cid-1",
		EditorBaseURL:     "https://editor.example.com",
		AllowedOrigins:    map[string]struct{}{"https://editor.example.com": {}},
		LoginServiceToken: "pat-1",
		SessionSecret:     []byte(testSecret),
	}
	client := NewLoginClient(cfg, srv.Client())
	ctx := context.Background()

	// 1. Open-redirect callback rejection
	if _, err := client.FinalizeAuthRequest(ctx, "req-evil", "sess-123", "tok-123"); err == nil {
		t.Fatal("expected untrusted callbackUrl to be rejected")
	}

	// 2. Password login -> MFA required -> TOTP verify
	mfaRes, err := client.SignInWithPassword(ctx, "alice@example.com", "Str0ng!Pass", "req-mfa")
	if err != nil || !mfaRes.MFARequired || mfaRes.UserID != "z-user-1" {
		t.Fatalf("expected mfa_required, got %+v err=%v", mfaRes, err)
	}
	cb, err := client.VerifyTOTPAndFinalize(ctx, mfaRes.SessionID, mfaRes.SessionToken, "123456", "req-ok")
	if err != nil || !strings.HasPrefix(cb, "https://editor.example.com/") {
		t.Fatalf("expected valid callback after TOTP, got %q err=%v", cb, err)
	}

	// 3. Forgot password enumeration safety
	if err := client.RequestPasswordReset(ctx, "missing@example.com"); err != nil || resetSent {
		t.Fatalf("expected silent no-op for missing email, err=%v resetSent=%v", err, resetSent)
	}
	if err := client.RequestPasswordReset(ctx, "alice@example.com"); err != nil || !resetSent {
		t.Fatalf("expected reset link for existing email, err=%v resetSent=%v", err, resetSent)
	}

	// 4. External IdP: refuse unverified auto-link
	emailVerified = false
	_, err = client.CompleteExternalIdpIntent(ctx, "intent-1", "tok", "req-ok")
	var le *LoginError
	if !errors.As(err, &le) || le.Code != "email_unverified" || linkCalled {
		t.Fatalf("expected email_unverified refusal without linking, got err=%v linkCalled=%v", err, linkCalled)
	}

	// 5. External IdP: refuse link when auto-linking is disabled
	emailVerified = true
	autoLinking = "AUTO_LINKING_OPTION_UNSPECIFIED"
	_, err = client.CompleteExternalIdpIntent(ctx, "intent-1", "tok", "req-ok")
	if !errors.As(err, &le) || le.Code != "identity_conflict" || linkCalled {
		t.Fatalf("expected identity_conflict when auto-linking disabled, got err=%v", err)
	}

	// 6. External IdP: link when auto-linking=EMAIL and verified=true
	autoLinking = "AUTO_LINKING_OPTION_EMAIL"
	cb, err = client.CompleteExternalIdpIntent(ctx, "intent-1", "tok", "req-ok")
	if err != nil || !linkCalled || !strings.HasPrefix(cb, "https://editor.example.com/") {
		t.Fatalf("expected verified email auto-link success, cb=%q err=%v linkCalled=%v", cb, err, linkCalled)
	}

	// 7. Register human user
	uid, em, err := client.RegisterHumanUser(ctx, "Alice", "Lee", "ALICE@example.com", "Str0ng!Pass")
	if err != nil || uid != "z-new-1" || em != "alice@example.com" || !createdUserCalled {
		t.Fatalf("expected user creation success, uid=%q em=%q err=%v", uid, em, err)
	}
}

type fakeUsers struct {
	resolveErr error
	user       *models.User
}

func (f fakeUsers) ResolveIdentity(_ context.Context, _ *auth.Claims, _ func(context.Context) (*auth.UserInfo, error)) (auth.Identity, error) {
	if f.resolveErr != nil {
		return auth.Identity{}, f.resolveErr
	}
	return auth.Identity{UserID: f.user.Id, Email: f.user.Email, AuthMethod: "zitadel"}, nil
}

func (f fakeUsers) GetByID(_ context.Context, _ string) (*models.User, error) {
	return f.user, nil
}

func TestHandlers_SessionLogoutAndCSRF(t *testing.T) {
	cfg := Config{
		Issuer:         "https://auth.example.com",
		ClientID:       "cid-1",
		EditorBaseURL:  "https://editor.example.com",
		AllowedOrigins: map[string]struct{}{"https://editor.example.com": {}},
		SessionSecret:  []byte(testSecret),
	}
	mod := New(Deps{
		Config: cfg,
		Users:  fakeUsers{user: &models.User{Id: "u-1", Email: "a@example.com"}},
	})
	app := fiber.New()
	mod.RegisterRoutes(app)

	// Unauthenticated session returns 200 isAuthenticated=false
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/auth/session", nil))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("session unauth failed: status=%v err=%v", resp, err)
	}
	var sbody map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&sbody)
	if sbody["isAuthenticated"] != false {
		t.Fatalf("expected isAuthenticated=false, got %+v", sbody)
	}

	// Unauthenticated /api/gettoken returns 401
	resp, err = app.Test(httptest.NewRequest(http.MethodGet, "/api/gettoken", nil))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/gettoken, got %v err=%v", resp, err)
	}

	// Cross-origin POST /api/auth/logout rejected with 403
	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Content-Type", "application/json")
	resp, err = app.Test(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF rejection, got %v err=%v", resp, err)
	}

	// Authenticated session cookie works on /api/auth/session and /api/gettoken
	enc, err := EncryptPayload(SessionPayload{
		SessionID:   "s1",
		AccessToken: "jwt-abc",
		ExpiresAt:   time.Now().Add(time.Hour).UnixMilli(),
		User:        AuthUser{ID: "u-1", Email: "a@example.com"},
	}, cfg.SessionSecret)
	if err != nil {
		t.Fatal(err)
	}
	sreq := httptest.NewRequest(http.MethodGet, "/api/gettoken", nil)
	sreq.Header.Set("Cookie", sessionCookieName+"="+enc)
	resp, err = app.Test(sreq)
	if err != nil || resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 on /api/gettoken with valid cookie, status=%d body=%s err=%v", resp.StatusCode, body, err)
	}
	var tbody map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&tbody)
	if tbody["tokenJWT"] != "jwt-abc" {
		t.Fatalf("unexpected tokenJWT: %+v", tbody)
	}
}
