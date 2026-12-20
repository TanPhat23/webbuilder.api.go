package platformauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const (
	loginHTTPTimeout = 10 * time.Second
	sessionLifetime  = "86400s"
	maxLoginBody     = 1 << 20
)

// LoginError is a structured, user-safe error emitted by Login V2 endpoints.
type LoginError struct {
	Code    string
	Message string
	Status  int
}

func (e *LoginError) Error() string {
	return e.Message
}

// LoginIdpSummary describes an active external identity provider.
type LoginIdpSummary struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Type               string `json:"type"`
	IsAutoCreation     bool   `json:"isAutoCreation"`
	IsCreationAllowed  bool   `json:"isCreationAllowed"`
	IsAutoLinkingEmail bool   `json:"isAutoLinkingEmail"`
	IsLinkingAllowed   bool   `json:"isLinkingAllowed"`
}

// AuthRequestSummary contains safe client-facing metadata for an active OIDC authRequest.
type AuthRequestSummary struct {
	ID        string   `json:"id"`
	ClientID  string   `json:"clientId"`
	Prompt    []string `json:"prompt"`
	LoginHint string   `json:"loginHint,omitempty"`
}

// LoginContextResponse is returned by GET /api/auth/context.
type LoginContextResponse struct {
	CustomLoginEnabled bool                `json:"customLoginEnabled"`
	Idps               []LoginIdpSummary   `json:"idps"`
	AuthRequest        *AuthRequestSummary `json:"authRequest"`
}

// PasswordLoginResult is returned by SignInWithPassword.
type PasswordLoginResult struct {
	MFARequired  bool
	RedirectURL  string
	SessionID    string
	SessionToken string
	UserID       string
}

// LoginClient wraps Zitadel v4.22.1 Login V2 REST APIs using an IAM_LOGIN_CLIENT PAT.
type LoginClient struct {
	cfg        Config
	httpClient *http.Client
}

// NewLoginClient constructs a new Zitadel Login V2 client.
func NewLoginClient(cfg Config, httpClient *http.Client) *LoginClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: loginHTTPTimeout}
	}
	return &LoginClient{
		cfg:        cfg,
		httpClient: httpClient,
	}
}

// ValidatePassword enforces Zitadel's default human password policy.
func ValidatePassword(password string) (string, bool) {
	if len(password) < 8 {
		return "Password must be at least 8 characters.", false
	}
	if len(password) >= 70 {
		return "Password must be less than 70 characters.", false
	}
	var hasLower, hasUpper, hasDigit, hasSymbol bool
	for _, r := range password {
		switch {
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	switch {
	case !hasLower:
		return "Password must include a lowercase letter.", false
	case !hasUpper:
		return "Password must include an uppercase letter.", false
	case !hasDigit:
		return "Password must include a number.", false
	case !hasSymbol:
		return "Password must include a symbol.", false
	}
	return "", true
}

// IsAllowedCallbackURL restricts OIDC finalize callback redirects to the editor or issuer origin.
func IsAllowedCallbackURL(raw, editorOrigin, issuer string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return false
	}
	got := normalizeOrigin(raw)
	if got == "" {
		return false
	}
	return got == normalizeOrigin(editorOrigin) || got == normalizeOrigin(issuer)
}

// IsSafeExternalAuthURL validates that external IdP auth URLs use HTTPS (or HTTP only on loopback).
func IsSafeExternalAuthURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" {
		return true
	}
	if scheme == "http" {
		host := strings.ToLower(u.Hostname())
		return host == "localhost" || host == "127.0.0.1"
	}
	return false
}

type apiResult struct {
	status  int
	body    []byte
	errMsg  string
	success bool
}

func (c *LoginClient) do(ctx context.Context, method, path string, payload any) (apiResult, error) {
	if c.cfg.Issuer == "" || c.cfg.LoginServiceToken == "" {
		return apiResult{}, &LoginError{
			Code:    "login_unavailable",
			Message: "Custom login service token is not configured.",
			Status:  http.StatusServiceUnavailable,
		}
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return apiResult{}, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.Issuer+path, bodyReader)
	if err != nil {
		return apiResult{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.cfg.LoginServiceToken)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return apiResult{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLoginBody))
	if err != nil {
		return apiResult{}, err
	}
	res := apiResult{
		status:  resp.StatusCode,
		body:    body,
		success: resp.StatusCode >= 200 && resp.StatusCode < 300,
	}
	if !res.success {
		var parsed struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &parsed) == nil && parsed.Message != "" {
			res.errMsg = parsed.Message
		}
	}
	return res, nil
}

// GetLoginContext returns enabled flag, active IdPs, and optional authRequest metadata.
func (c *LoginClient) GetLoginContext(ctx context.Context, authRequestID string) LoginContextResponse {
	if !c.cfg.IsCustomLoginEnabled() {
		return LoginContextResponse{
			CustomLoginEnabled: false,
			Idps:               []LoginIdpSummary{},
		}
	}
	idps := c.ListActiveIdps(ctx)
	var summary *AuthRequestSummary
	if trimmed := strings.TrimSpace(authRequestID); trimmed != "" {
		summary = c.GetAuthRequest(ctx, trimmed)
	}
	return LoginContextResponse{
		CustomLoginEnabled: true,
		Idps:               idps,
		AuthRequest:        summary,
	}
}

// ListActiveIdps fetches active identity providers from Zitadel login settings.
func (c *LoginClient) ListActiveIdps(ctx context.Context) []LoginIdpSummary {
	query := "?ctx.instance=true"
	if c.cfg.LoginOrgID != "" {
		query = "?ctx.orgId=" + url.QueryEscape(c.cfg.LoginOrgID)
	}
	res, err := c.do(ctx, http.MethodGet, "/v2/settings/login/idps"+query, nil)
	if err != nil || !res.success {
		res, err = c.do(ctx, http.MethodGet, "/v2/settings/login/idps", nil)
		if err != nil || !res.success {
			return []LoginIdpSummary{}
		}
	}
	var payload struct {
		IdentityProviders []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Type    string `json:"type"`
			Options *struct {
				IsLinkingAllowed  bool   `json:"isLinkingAllowed"`
				IsCreationAllowed bool   `json:"isCreationAllowed"`
				IsAutoCreation    bool   `json:"isAutoCreation"`
				AutoLinking       string `json:"autoLinking"`
			} `json:"options"`
		} `json:"identityProviders"`
	}
	if json.Unmarshal(res.body, &payload) != nil {
		return []LoginIdpSummary{}
	}
	out := make([]LoginIdpSummary, 0, len(payload.IdentityProviders))
	for _, idp := range payload.IdentityProviders {
		if idp.ID == "" {
			continue
		}
		item := LoginIdpSummary{
			ID:   idp.ID,
			Name: idp.Name,
			Type: idp.Type,
		}
		if idp.Options != nil {
			item.IsLinkingAllowed = idp.Options.IsLinkingAllowed
			item.IsCreationAllowed = idp.Options.IsCreationAllowed
			item.IsAutoCreation = idp.Options.IsAutoCreation
			item.IsAutoLinkingEmail = idp.Options.AutoLinking == "AUTO_LINKING_OPTION_EMAIL"
		}
		out = append(out, item)
	}
	return out
}

// GetAuthRequest retrieves safe metadata for an OIDC authRequest ID.
func (c *LoginClient) GetAuthRequest(ctx context.Context, authRequestID string) *AuthRequestSummary {
	res, err := c.do(ctx, http.MethodGet, "/v2/oidc/auth_requests/"+url.PathEscape(authRequestID), nil)
	if err != nil || !res.success {
		return nil
	}
	var payload struct {
		AuthRequest *struct {
			ID        string   `json:"id"`
			ClientID  string   `json:"clientId"`
			Prompt    []string `json:"prompt"`
			LoginHint string   `json:"loginHint"`
		} `json:"authRequest"`
	}
	if json.Unmarshal(res.body, &payload) != nil || payload.AuthRequest == nil || payload.AuthRequest.ID == "" {
		return nil
	}
	prompts := payload.AuthRequest.Prompt
	if prompts == nil {
		prompts = []string{}
	}
	return &AuthRequestSummary{
		ID:        payload.AuthRequest.ID,
		ClientID:  payload.AuthRequest.ClientID,
		Prompt:    prompts,
		LoginHint: payload.AuthRequest.LoginHint,
	}
}

func isMFARequiredMessage(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "mfa") ||
		strings.Contains(lower, "multi-factor") ||
		strings.Contains(lower, "second factor") ||
		strings.Contains(lower, "totp") ||
		strings.Contains(lower, "passkey") ||
		strings.Contains(lower, "otp")
}

// FinalizeAuthRequest binds a verified Zitadel session to an OIDC authRequest.
func (c *LoginClient) FinalizeAuthRequest(ctx context.Context, authRequestID, sessionID, sessionToken string) (string, error) {
	res, err := c.do(ctx, http.MethodPost, "/v2/oidc/auth_requests/"+url.PathEscape(authRequestID), map[string]any{
		"session": map[string]string{
			"sessionId":    sessionID,
			"sessionToken": sessionToken,
		},
	})
	if err != nil {
		return "", err
	}
	if !res.success {
		if isMFARequiredMessage(res.errMsg) {
			return "", &LoginError{Code: "mfa_required", Message: res.errMsg, Status: http.StatusForbidden}
		}
		return "", &LoginError{
			Code:    "auth_failed",
			Message: "Could not complete sign-in request. Please try again.",
			Status:  http.StatusBadRequest,
		}
	}
	var payload struct {
		CallbackURL string `json:"callbackUrl"`
	}
	if json.Unmarshal(res.body, &payload) != nil || payload.CallbackURL == "" {
		return "", &LoginError{
			Code:    "auth_failed",
			Message: "Invalid callback response from identity provider.",
			Status:  http.StatusBadGateway,
		}
	}
	if !IsAllowedCallbackURL(payload.CallbackURL, c.cfg.EditorBaseURL, c.cfg.Issuer) {
		return "", &LoginError{
			Code:    "auth_failed",
			Message: "Unexpected redirect destination rejected.",
			Status:  http.StatusBadGateway,
		}
	}
	return payload.CallbackURL, nil
}

func (c *LoginClient) getSessionUserID(ctx context.Context, sessionID string) string {
	res, err := c.do(ctx, http.MethodGet, "/v2/sessions/"+url.PathEscape(sessionID), nil)
	if err != nil || !res.success {
		return ""
	}
	var payload struct {
		Session *struct {
			Factors *struct {
				User *struct {
					ID string `json:"id"`
				} `json:"user"`
			} `json:"factors"`
		} `json:"session"`
	}
	if json.Unmarshal(res.body, &payload) != nil || payload.Session == nil || payload.Session.Factors == nil || payload.Session.Factors.User == nil {
		return ""
	}
	return payload.Session.Factors.User.ID
}

// SignInWithPassword creates a Zitadel session with user + password checks and finalizes authRequest.
func (c *LoginClient) SignInWithPassword(ctx context.Context, email, password, authRequestID string) (PasswordLoginResult, error) {
	res, err := c.do(ctx, http.MethodPost, "/v2/sessions", map[string]any{
		"checks": map[string]any{
			"user":     map[string]string{"loginName": strings.TrimSpace(email)},
			"password": map[string]string{"password": password},
		},
		"lifetime": sessionLifetime,
	})
	if err != nil {
		return PasswordLoginResult{}, err
	}
	if !res.success {
		if res.status == http.StatusBadRequest || res.status == http.StatusUnauthorized || res.status == http.StatusNotFound {
			return PasswordLoginResult{}, &LoginError{
				Code:    "invalid_credentials",
				Message: "Invalid email or password.",
				Status:  http.StatusUnauthorized,
			}
		}
		return PasswordLoginResult{}, &LoginError{
			Code:    "login_unavailable",
			Message: "Sign-in is temporarily unavailable. Please try again.",
			Status:  http.StatusServiceUnavailable,
		}
	}
	var session struct {
		SessionID    string `json:"sessionId"`
		SessionToken string `json:"sessionToken"`
	}
	if json.Unmarshal(res.body, &session) != nil || session.SessionID == "" || session.SessionToken == "" {
		return PasswordLoginResult{}, &LoginError{
			Code:    "auth_failed",
			Message: "Unexpected session response from identity provider.",
			Status:  http.StatusBadGateway,
		}
	}
	if strings.TrimSpace(authRequestID) == "" {
		return PasswordLoginResult{RedirectURL: "/api/auth/login?redirect=/dashboard"}, nil
	}
	callbackURL, err := c.FinalizeAuthRequest(ctx, authRequestID, session.SessionID, session.SessionToken)
	if err != nil {
		var le *LoginError
		if errors.As(err, &le) && le.Code == "mfa_required" {
			return PasswordLoginResult{
				MFARequired:  true,
				SessionID:    session.SessionID,
				SessionToken: session.SessionToken,
				UserID:       c.getSessionUserID(ctx, session.SessionID),
			}, nil
		}
		return PasswordLoginResult{}, err
	}
	return PasswordLoginResult{RedirectURL: callbackURL}, nil
}

// VerifyTOTPAndFinalize updates a pending session with a TOTP check and finalizes authRequest.
func (c *LoginClient) VerifyTOTPAndFinalize(ctx context.Context, sessionID, sessionToken, code, authRequestID string) (string, error) {
	res, err := c.do(ctx, http.MethodPatch, "/v2/sessions/"+url.PathEscape(sessionID), map[string]any{
		"checks": map[string]any{
			"totp": map[string]string{"code": strings.TrimSpace(code)},
		},
		"sessionToken": sessionToken,
	})
	if err != nil {
		return "", err
	}
	if !res.success {
		return "", &LoginError{
			Code:    "mfa_failed",
			Message: "Invalid verification code. Please try again.",
			Status:  http.StatusUnauthorized,
		}
	}
	var updated struct {
		SessionToken string `json:"sessionToken"`
	}
	if json.Unmarshal(res.body, &updated) != nil || updated.SessionToken == "" {
		return "", &LoginError{
			Code:    "auth_failed",
			Message: "Unexpected session update response.",
			Status:  http.StatusBadGateway,
		}
	}
	if strings.TrimSpace(authRequestID) == "" {
		return "/api/auth/login?redirect=/dashboard", nil
	}
	return c.FinalizeAuthRequest(ctx, authRequestID, sessionID, updated.SessionToken)
}

// RegisterHumanUser creates an unverified human user and triggers Zitadel's verification email.
func (c *LoginClient) RegisterHumanUser(ctx context.Context, firstName, lastName, email, password string) (userID, normalizedEmail string, err error) {
	if msg, ok := ValidatePassword(password); !ok {
		return "", "", &LoginError{Code: "invalid_password", Message: msg, Status: http.StatusBadRequest}
	}
	normalizedEmail = strings.ToLower(strings.TrimSpace(email))
	body := map[string]any{
		"username": normalizedEmail,
		"profile": map[string]string{
			"givenName":         strings.TrimSpace(firstName),
			"familyName":        strings.TrimSpace(lastName),
			"preferredLanguage": "en",
		},
		"email": map[string]any{
			"email":      normalizedEmail,
			"isVerified": false,
			"sendCode": map[string]string{
				"urlTemplate": c.cfg.EditorBaseURL + "/verify-email?userId={{.UserID}}&code={{.Code}}",
			},
		},
		"password": map[string]any{
			"password":       password,
			"changeRequired": false,
		},
	}
	if c.cfg.LoginOrgID != "" {
		body["organization"] = map[string]string{"orgId": c.cfg.LoginOrgID}
	}
	res, err := c.do(ctx, http.MethodPost, "/v2/users/human", body)
	if err != nil {
		return "", "", err
	}
	if !res.success {
		lower := strings.ToLower(res.errMsg)
		if res.status == http.StatusConflict || strings.Contains(lower, "already exists") {
			return "", "", &LoginError{
				Code:    "email_exists",
				Message: "An account with this email already exists. Try signing in instead.",
				Status:  http.StatusConflict,
			}
		}
		if res.status == http.StatusBadRequest && strings.Contains(lower, "password") {
			return "", "", &LoginError{
				Code:    "invalid_password",
				Message: "Password does not meet security requirements.",
				Status:  http.StatusBadRequest,
			}
		}
		return "", "", &LoginError{
			Code:    "auth_failed",
			Message: "Could not create account. Please try again.",
			Status:  http.StatusBadRequest,
		}
	}
	var created struct {
		UserID string `json:"userId"`
	}
	if json.Unmarshal(res.body, &created) != nil || created.UserID == "" {
		return "", "", &LoginError{
			Code:    "auth_failed",
			Message: "Unexpected user creation response.",
			Status:  http.StatusBadGateway,
		}
	}
	return created.UserID, normalizedEmail, nil
}

// VerifyUserEmail submits an email verification code to Zitadel.
func (c *LoginClient) VerifyUserEmail(ctx context.Context, userID, code string) error {
	res, err := c.do(ctx, http.MethodPost, "/v2/users/"+url.PathEscape(strings.TrimSpace(userID))+"/email/verify", map[string]string{
		"verificationCode": strings.TrimSpace(code),
	})
	if err != nil {
		return err
	}
	if !res.success {
		return &LoginError{
			Code:    "invalid_code",
			Message: "Invalid or expired verification code.",
			Status:  http.StatusBadRequest,
		}
	}
	return nil
}

// ResendEmailVerification triggers a fresh verification email from Zitadel.
func (c *LoginClient) ResendEmailVerification(ctx context.Context, userID string) error {
	res, err := c.do(ctx, http.MethodPost, "/v2/users/"+url.PathEscape(strings.TrimSpace(userID))+"/email/send", map[string]any{
		"sendLink": map[string]string{
			"urlTemplate": c.cfg.EditorBaseURL + "/verify-email?userId={{.UserID}}&code={{.Code}}",
		},
	})
	if err != nil {
		return err
	}
	if !res.success {
		return &LoginError{
			Code:    "auth_failed",
			Message: "Could not resend verification code. Please try again.",
			Status:  http.StatusBadRequest,
		}
	}
	return nil
}

type emailMatch struct {
	userID        string
	emailVerified bool
}

func (c *LoginClient) findUsersByEmail(ctx context.Context, email string) []emailMatch {
	res, err := c.do(ctx, http.MethodPost, "/v2/users", map[string]any{
		"query": map[string]any{"limit": 2, "offset": "0"},
		"queries": []map[string]any{
			{
				"emailQuery": map[string]string{
					"email":  strings.TrimSpace(email),
					"method": "TEXT_QUERY_METHOD_EQUALS_IGNORE_CASE",
				},
			},
		},
	})
	if err != nil || !res.success {
		return nil
	}
	var payload struct {
		Result []struct {
			UserID string `json:"userId"`
			Human  *struct {
				Email *struct {
					IsVerified bool `json:"isVerified"`
				} `json:"email"`
			} `json:"human"`
		} `json:"result"`
	}
	if json.Unmarshal(res.body, &payload) != nil {
		return nil
	}
	out := make([]emailMatch, 0, len(payload.Result))
	for _, u := range payload.Result {
		if u.UserID == "" {
			continue
		}
		verified := u.Human != nil && u.Human.Email != nil && u.Human.Email.IsVerified
		out = append(out, emailMatch{userID: u.UserID, emailVerified: verified})
	}
	return out
}

// RequestPasswordReset sends a reset link when a unique account matches email.
// Missing or ambiguous matches return nil silently to prevent user enumeration.
func (c *LoginClient) RequestPasswordReset(ctx context.Context, email string) error {
	matches := c.findUsersByEmail(ctx, email)
	if len(matches) != 1 {
		return nil
	}
	_, err := c.do(ctx, http.MethodPost, "/v2/users/"+url.PathEscape(matches[0].userID)+"/password_reset", map[string]any{
		"sendLink": map[string]string{
			"notificationType": "NOTIFICATION_TYPE_Email",
			"urlTemplate":      c.cfg.EditorBaseURL + "/forgot-password?step=reset&userId={{.UserID}}&code={{.Code}}",
		},
	})
	return err
}

// CompletePasswordReset updates a user's password using a verification code.
func (c *LoginClient) CompletePasswordReset(ctx context.Context, userID, code, newPassword string) error {
	if msg, ok := ValidatePassword(newPassword); !ok {
		return &LoginError{Code: "invalid_password", Message: msg, Status: http.StatusBadRequest}
	}
	res, err := c.do(ctx, http.MethodPost, "/v2/users/"+url.PathEscape(strings.TrimSpace(userID))+"/password", map[string]any{
		"verificationCode": strings.TrimSpace(code),
		"newPassword": map[string]any{
			"password":       newPassword,
			"changeRequired": false,
		},
	})
	if err != nil {
		return err
	}
	if !res.success {
		return &LoginError{
			Code:    "invalid_code",
			Message: "Invalid or expired reset code.",
			Status:  http.StatusBadRequest,
		}
	}
	return nil
}

// StartExternalIdpIntent creates a Zitadel IdP intent and returns its external redirect URL.
func (c *LoginClient) StartExternalIdpIntent(ctx context.Context, idpID string) (string, error) {
	res, err := c.do(ctx, http.MethodPost, "/v2/idp_intents", map[string]any{
		"idpId": strings.TrimSpace(idpID),
		"urls": map[string]string{
			"successUrl": c.cfg.EditorBaseURL + "/api/auth/idp/callback",
			"failureUrl": c.cfg.EditorBaseURL + "/sign-in?error=oauth_error",
		},
	})
	if err != nil {
		return "", err
	}
	if !res.success {
		return "", &LoginError{
			Code:    "login_unavailable",
			Message: "Could not start external sign-in.",
			Status:  http.StatusBadGateway,
		}
	}
	var payload struct {
		AuthURL string `json:"authUrl"`
	}
	if json.Unmarshal(res.body, &payload) != nil || !IsSafeExternalAuthURL(payload.AuthURL) {
		return "", &LoginError{
			Code:    "oauth_error",
			Message: "Identity provider returned an unsafe redirect URL.",
			Status:  http.StatusBadGateway,
		}
	}
	return payload.AuthURL, nil
}

// CompleteExternalIdpIntent resolves an IdP callback, enforces safe email auto-linking rules,
// optionally provisions a new human user, creates a session, and finalizes authRequest.
func (c *LoginClient) CompleteExternalIdpIntent(ctx context.Context, idpIntentID, idpIntentToken, authRequestID string) (string, error) {
	res, err := c.do(ctx, http.MethodPost, "/v2/idp_intents/"+url.PathEscape(strings.TrimSpace(idpIntentID)), map[string]string{
		"idpIntentToken": strings.TrimSpace(idpIntentToken),
	})
	if err != nil {
		return "", err
	}
	if !res.success {
		return "", &LoginError{
			Code:    "oauth_error",
			Message: "External sign-in could not be verified.",
			Status:  http.StatusUnauthorized,
		}
	}
	var intent struct {
		UserID         string `json:"userId"`
		IdpInformation *struct {
			IdpID          string         `json:"idpId"`
			UserID         string         `json:"userId"`
			UserName       string         `json:"userName"`
			RawInformation map[string]any `json:"rawInformation"`
		} `json:"idpInformation"`
		AddHumanUser *struct {
			Profile *struct {
				GivenName   string `json:"givenName"`
				FamilyName  string `json:"familyName"`
				DisplayName string `json:"displayName"`
			} `json:"profile"`
			Email *struct {
				Email      string `json:"email"`
				IsVerified *bool  `json:"isVerified"`
			} `json:"email"`
		} `json:"addHumanUser"`
	}
	if json.Unmarshal(res.body, &intent) != nil || intent.IdpInformation == nil {
		return "", &LoginError{
			Code:    "oauth_error",
			Message: "Invalid response from external sign-in.",
			Status:  http.StatusBadGateway,
		}
	}

	userID := strings.TrimSpace(intent.UserID)
	if userID == "" {
		idps := c.ListActiveIdps(ctx)
		var idpCfg *LoginIdpSummary
		for i := range idps {
			if idps[i].ID == intent.IdpInformation.IdpID {
				idpCfg = &idps[i]
				break
			}
		}

		email := ""
		if intent.AddHumanUser != nil && intent.AddHumanUser.Email != nil && strings.Contains(intent.AddHumanUser.Email.Email, "@") {
			email = strings.ToLower(strings.TrimSpace(intent.AddHumanUser.Email.Email))
		} else if rawEmail, ok := intent.IdpInformation.RawInformation["email"].(string); ok && strings.Contains(rawEmail, "@") {
			email = strings.ToLower(strings.TrimSpace(rawEmail))
		} else if strings.Contains(intent.IdpInformation.UserName, "@") {
			email = strings.ToLower(strings.TrimSpace(intent.IdpInformation.UserName))
		}

		emailVerified := false
		if rawVerified, ok := intent.IdpInformation.RawInformation["email_verified"].(bool); ok {
			emailVerified = rawVerified
		} else if intent.AddHumanUser != nil && intent.AddHumanUser.Email != nil && intent.AddHumanUser.Email.IsVerified != nil {
			emailVerified = *intent.AddHumanUser.Email.IsVerified
		}

		if email != "" {
			matches := c.findUsersByEmail(ctx, email)
			if len(matches) > 1 {
				return "", &LoginError{
					Code:    "identity_conflict",
					Message: "Multiple accounts match this email address.",
					Status:  http.StatusConflict,
				}
			}
			if len(matches) == 1 {
				if idpCfg == nil || !idpCfg.IsAutoLinkingEmail {
					return "", &LoginError{
						Code:    "identity_conflict",
						Message: "An account with this email already exists.",
						Status:  http.StatusConflict,
					}
				}
				if !emailVerified {
					return "", &LoginError{
						Code:    "email_unverified",
						Message: "Email must be verified before linking this account.",
						Status:  http.StatusUnauthorized,
					}
				}
				linkRes, linkErr := c.do(ctx, http.MethodPost, "/v2/users/"+url.PathEscape(matches[0].userID)+"/links", map[string]string{
					"idpId":    intent.IdpInformation.IdpID,
					"userId":   intent.IdpInformation.UserID,
					"userName": firstNonEmpty(intent.IdpInformation.UserName, email),
				})
				if linkErr != nil || !linkRes.success {
					return "", &LoginError{
						Code:    "identity_conflict",
						Message: "Could not link external account.",
						Status:  http.StatusConflict,
					}
				}
				userID = matches[0].userID
			}
		}

		if userID == "" {
			if idpCfg == nil || (!idpCfg.IsAutoCreation && !idpCfg.IsCreationAllowed) {
				return "", &LoginError{
					Code:    "auth_failed",
					Message: "Account creation via this provider is disabled.",
					Status:  http.StatusForbidden,
				}
			}
			if email == "" {
				return "", &LoginError{
					Code:    "email_required",
					Message: "Your provider did not return an email address.",
					Status:  http.StatusBadRequest,
				}
			}
			givenName := strings.Split(email, "@")[0]
			familyName := "-"
			displayName := ""
			if intent.AddHumanUser != nil && intent.AddHumanUser.Profile != nil {
				if t := strings.TrimSpace(intent.AddHumanUser.Profile.GivenName); t != "" {
					givenName = t
				}
				if t := strings.TrimSpace(intent.AddHumanUser.Profile.FamilyName); t != "" {
					familyName = t
				}
				displayName = strings.TrimSpace(intent.AddHumanUser.Profile.DisplayName)
			}
			createBody := map[string]any{
				"username": email,
				"profile": map[string]string{
					"givenName":         givenName,
					"familyName":        familyName,
					"displayName":       displayName,
					"preferredLanguage": "en",
				},
				"email": map[string]any{
					"email":      email,
					"isVerified": emailVerified,
				},
				"idpLinks": []map[string]string{
					{
						"idpId":    intent.IdpInformation.IdpID,
						"userId":   intent.IdpInformation.UserID,
						"userName": firstNonEmpty(intent.IdpInformation.UserName, email),
					},
				},
			}
			if c.cfg.LoginOrgID != "" {
				createBody["organization"] = map[string]string{"orgId": c.cfg.LoginOrgID}
			}
			createRes, createErr := c.do(ctx, http.MethodPost, "/v2/users/human", createBody)
			if createErr != nil || !createRes.success {
				return "", &LoginError{
					Code:    "auth_failed",
					Message: "Could not create account from external provider.",
					Status:  http.StatusBadRequest,
				}
			}
			var created struct {
				UserID string `json:"userId"`
			}
			if json.Unmarshal(createRes.body, &created) != nil || created.UserID == "" {
				return "", &LoginError{
					Code:    "auth_failed",
					Message: "Unexpected account creation response.",
					Status:  http.StatusBadGateway,
				}
			}
			userID = created.UserID
		}
	}

	sessionRes, err := c.do(ctx, http.MethodPost, "/v2/sessions", map[string]any{
		"checks": map[string]any{
			"user": map[string]string{"userId": userID},
			"idpIntent": map[string]string{
				"idpIntentId":    strings.TrimSpace(idpIntentID),
				"idpIntentToken": strings.TrimSpace(idpIntentToken),
			},
		},
		"lifetime": sessionLifetime,
	})
	if err != nil || !sessionRes.success {
		return "", &LoginError{
			Code:    "auth_failed",
			Message: "Could not create session after external sign-in.",
			Status:  http.StatusUnauthorized,
		}
	}
	var session struct {
		SessionID    string `json:"sessionId"`
		SessionToken string `json:"sessionToken"`
	}
	if json.Unmarshal(sessionRes.body, &session) != nil || session.SessionID == "" || session.SessionToken == "" {
		return "", &LoginError{
			Code:    "auth_failed",
			Message: "Unexpected session response.",
			Status:  http.StatusBadGateway,
		}
	}

	if strings.TrimSpace(authRequestID) == "" {
		return "/api/auth/login?redirect=/dashboard", nil
	}
	return c.FinalizeAuthRequest(ctx, authRequestID, session.SessionID, session.SessionToken)
}
