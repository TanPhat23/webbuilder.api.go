package platformauth

import (
	"context"
	"errors"
	"log"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/google/uuid"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
)

// UserProfileLookup resolves verified Zitadel claims and loads the WebBuilder user row.
type UserProfileLookup interface {
	ResolveIdentity(ctx context.Context, claims *auth.Claims, fetchUserInfo func(context.Context) (*auth.UserInfo, error)) (auth.Identity, error)
	GetByID(ctx context.Context, userID string) (*models.User, error)
}

// Deps configures the platformauth module.
type Deps struct {
	Config         Config
	OIDC           *OIDCClient
	Login          *LoginClient
	AccessVerifier auth.TokenVerifier
	UserInfo       auth.UserInfoFetcher
	Users          UserProfileLookup
}

// Module owns all platform OIDC BFF, Login V2, and encrypted session cookie routes.
type Module struct {
	cfg            Config
	oidc           *OIDCClient
	login          *LoginClient
	accessVerifier auth.TokenVerifier
	userInfo       auth.UserInfoFetcher
	users          UserProfileLookup
}

// New constructs a platformauth Module.
func New(deps Deps) *Module {
	cfg := deps.Config
	oidc := deps.OIDC
	if oidc == nil {
		oidc = NewOIDCClient(cfg, nil)
	}
	login := deps.Login
	if login == nil {
		login = NewLoginClient(cfg, nil)
	}
	return &Module{
		cfg:            cfg,
		oidc:           oidc,
		login:          login,
		accessVerifier: deps.AccessVerifier,
		userInfo:       deps.UserInfo,
		users:          deps.Users,
	}
}

// RegisterRoutes mounts /api/auth/* and /api/gettoken directly on the root Fiber app
// (outside /api/v1 Bearer-JWT middleware).
func (m *Module) RegisterRoutes(app *fiber.App) {
	if m == nil || app == nil {
		return
	}

	strictAuthLimit := limiter.New(limiter.Config{
		Max:        20,
		Expiration: time.Minute,
	})

	g := app.Group("/api/auth")
	g.Get("/login", m.handleLogin)
	g.Get("/callback", m.handleCallback)
	g.Get("/session", m.handleSession)
	g.Post("/logout", m.handleLogout)
	g.Get("/context", m.handleContext)
	g.Post("/password-login", strictAuthLimit, m.handlePasswordLogin)
	g.Post("/mfa", strictAuthLimit, m.handleMFA)
	g.Post("/register", strictAuthLimit, m.handleRegister)
	g.Post("/verify-email", strictAuthLimit, m.handleVerifyEmail)
	g.Post("/forgot-password", strictAuthLimit, m.handleForgotPassword)
	g.Post("/reset-password", strictAuthLimit, m.handleResetPassword)
	g.Get("/idp/start", strictAuthLimit, m.handleIdpStart)
	g.Get("/idp/callback", m.handleIdpCallback)

	app.Get("/api/gettoken", m.handleGetToken)
}

func noStore(c fiber.Ctx) {
	c.Set("Cache-Control", "private, no-store")
}

func (m *Module) requireOIDCReady(c fiber.Ctx) bool {
	if err := m.cfg.validateReady(); err != nil {
		log.Printf("[platformauth] OIDC not configured: %v", err)
		_ = c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"code":  "login_unavailable",
			"error": "Authentication service is not configured.",
		})
		return false
	}
	return true
}

func (m *Module) checkCSRF(c fiber.Ctx) bool {
	if m.cfg.ValidateOrigin(c.Get("Origin"), c.Get("Referer")) {
		return true
	}
	_ = c.Status(fiber.StatusForbidden).JSON(fiber.Map{
		"code":  "auth_failed",
		"error": "Cross-site requests are not allowed.",
	})
	return false
}

func (m *Module) redirectWithClearOAuth(c fiber.Ctx, location string) error {
	noStore(c)
	clearSingleCookie(c, oauthCookieName, isSecureRequest(c, m.cfg.IsProd))
	return c.Redirect().Status(fiber.StatusFound).To(location)
}

func (m *Module) redirectWithClearLoginFlow(c fiber.Ctx, location string) error {
	noStore(c)
	clearSingleCookie(c, loginFlowCookieName, isSecureRequest(c, m.cfg.IsProd))
	return c.Redirect().Status(fiber.StatusFound).To(location)
}

func (m *Module) handleLogin(c fiber.Ctx) error {
	noStore(c)
	if err := m.cfg.validateReady(); err != nil {
		log.Printf("[platformauth/login] OIDC not configured: %v", err)
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=login_unavailable")
	}

	safeRedirect := "/dashboard"
	if requested := strings.TrimSpace(c.Query("redirect")); requested != "" {
		safeRedirect = ValidateSafeRedirect(requested)
	}
	mode := strings.TrimSpace(c.Query("mode"))

	disc, err := m.oidc.Discover(c.RequestCtx())
	if err != nil {
		log.Printf("[platformauth/login] OIDC discovery failed: %v", err)
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=login_unavailable")
	}

	verifier, challenge, err := generatePKCEPair()
	if err != nil {
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=login_unavailable")
	}
	state, err := generateRandomToken(32)
	if err != nil {
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=login_unavailable")
	}
	nonce, err := generateRandomToken(32)
	if err != nil {
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=login_unavailable")
	}

	authURL, err := url.Parse(disc.AuthorizationEndpoint)
	if err != nil {
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=login_unavailable")
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", m.cfg.ClientID)
	q.Set("redirect_uri", m.cfg.RedirectURI)
	q.Set("scope", m.cfg.Scopes)
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	if mode == "signup" {
		q.Set("prompt", "create")
	}
	authURL.RawQuery = q.Encode()

	err = setSingleEncryptedCookie(c, oauthCookieName, OAuthStatePayload{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: verifier,
		Redirect:     safeRedirect,
		CreatedAt:    time.Now().UnixMilli(),
	}, m.cfg.SessionSecret, oauthMaxAgeSeconds, isSecureRequest(c, m.cfg.IsProd))
	if err != nil {
		log.Printf("[platformauth/login] Failed to seal oauth cookie: %v", err)
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=login_unavailable")
	}
	return c.Redirect().Status(fiber.StatusFound).To(authURL.String())
}

func (m *Module) handleCallback(c fiber.Ctx) error {
	noStore(c)
	if err := m.cfg.validateReady(); err != nil {
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error=login_unavailable")
	}
	if c.Query("error") != "" {
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error=oauth_error")
	}

	code := strings.TrimSpace(c.Query("code"))
	state := strings.TrimSpace(c.Query("state"))
	if code == "" || state == "" {
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error=invalid_callback")
	}

	var oauthState OAuthStatePayload
	rawOAuth := c.Cookies(oauthCookieName)
	if !DecryptPayload(rawOAuth, m.cfg.SessionSecret, &oauthState) ||
		oauthState.State == "" ||
		time.Now().UnixMilli()-oauthState.CreatedAt > oauthMaxAgeSeconds*1000 ||
		!timingSafeEqualStrings(state, oauthState.State) {
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error=invalid_state")
	}

	disc, err := m.oidc.Discover(c.RequestCtx())
	if err != nil {
		log.Printf("[platformauth/callback] Discovery failed: %v", err)
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error=login_unavailable")
	}

	tokens, err := m.oidc.ExchangeCode(c.RequestCtx(), disc, code, oauthState.CodeVerifier)
	if err != nil {
		log.Printf("[platformauth/callback] Code exchange failed: %v", err)
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error=auth_failed")
	}

	idClaims, err := m.oidc.VerifyIDToken(c.RequestCtx(), tokens.IDToken, oauthState.Nonce, disc.JWKSURI)
	if err != nil {
		log.Printf("[platformauth/callback] ID token verification failed: %v", err)
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error=auth_failed")
	}

	authUser, errCode, err := m.resolveUser(c.RequestCtx(), tokens.AccessToken, idClaims)
	if err != nil {
		log.Printf("[platformauth/callback] User resolution failed for sub=%s code=%s: %v", idClaims.Subject, errCode, err)
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error="+url.QueryEscape(errCode))
	}

	session := SessionPayload{
		SessionID:    uuid.NewString(),
		AccessToken:  tokens.AccessToken,
		RefreshToken: tokens.RefreshToken,
		ExpiresAt:    time.Now().UnixMilli() + tokens.ExpiresIn*1000,
		User:         authUser,
	}
	isSecure := isSecureRequest(c, m.cfg.IsProd)
	if err := setSessionCookies(c, session, m.cfg.SessionSecret, isSecure); err != nil {
		log.Printf("[platformauth/callback] Failed to write session cookies: %v", err)
		return m.redirectWithClearOAuth(c, m.cfg.EditorBaseURL+"/sign-in?error=auth_failed")
	}
	clearSingleCookie(c, oauthCookieName, isSecure)
	return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + ValidateSafeRedirect(oauthState.Redirect))
}

func (m *Module) resolveUser(ctx context.Context, accessToken string, idClaims IDTokenClaims) (AuthUser, string, error) {
	if m.users == nil {
		return AuthUser{}, "login_unavailable", errors.New("user service not configured")
	}

	claims := &auth.Claims{
		Subject:          idClaims.Subject,
		Email:            idClaims.Email,
		EmailVerified:    idClaims.EmailVerified,
		HasEmailVerified: idClaims.HasEmailVerified,
		GivenName:        idClaims.GivenName,
		FamilyName:       idClaims.FamilyName,
		Name:             idClaims.Name,
		Picture:          idClaims.Picture,
		ExpiresAt:        time.Now().Add(time.Hour),
	}

	if m.accessVerifier != nil {
		if accessClaims, err := m.accessVerifier.Verify(ctx, accessToken); err == nil && accessClaims != nil {
			claims = accessClaims
			if claims.Email == "" && idClaims.Email != "" {
				claims.Email = idClaims.Email
				if !claims.HasEmailVerified {
					claims.EmailVerified = idClaims.EmailVerified
					claims.HasEmailVerified = idClaims.HasEmailVerified
				}
			}
			if claims.GivenName == "" {
				claims.GivenName = idClaims.GivenName
			}
			if claims.FamilyName == "" {
				claims.FamilyName = idClaims.FamilyName
			}
			if claims.Name == "" {
				claims.Name = idClaims.Name
			}
			if claims.Picture == "" {
				claims.Picture = idClaims.Picture
			}
		}
	}

	var fetchUserInfo func(context.Context) (*auth.UserInfo, error)
	if m.userInfo != nil {
		fetchUserInfo = func(fctx context.Context) (*auth.UserInfo, error) {
			return m.userInfo.Fetch(fctx, accessToken, claims.Subject, claims.ExpiresAt)
		}
	}

	identity, err := m.users.ResolveIdentity(ctx, claims, fetchUserInfo)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrIdentityConflict):
			return AuthUser{}, "identity_conflict", err
		case errors.Is(err, auth.ErrEmailUnverifiedConflict):
			return AuthUser{}, "email_unverified", err
		case errors.Is(err, auth.ErrEmailRequired):
			return AuthUser{}, "email_required", err
		default:
			return AuthUser{}, "auth_failed", err
		}
	}

	row, err := m.users.GetByID(ctx, identity.UserID)
	if err != nil || row == nil {
		return AuthUser{}, "auth_failed", errors.New("failed to load resolved user profile")
	}

	sub := idClaims.Subject
	if row.AuthSub != nil && *row.AuthSub != "" {
		sub = *row.AuthSub
	}
	return AuthUser{
		ID:        row.Id,
		Sub:       sub,
		Email:     row.Email,
		FirstName: deref(row.FirstName),
		LastName:  deref(row.LastName),
		Username:  deref(row.Username),
		Bio:       deref(row.Bio),
		Address:   deref(row.Address),
		ImageURL:  deref(row.ImageUrl),
		CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: row.UpdatedAt.UTC().Format(time.RFC3339),
	}, "", nil
}

func (m *Module) readAndRefreshSession(c fiber.Ctx) (session *SessionPayload, expired bool) {
	if !m.cfg.IsOIDCReady() {
		return nil, false
	}
	raw := readChunkedCookie(c, sessionCookieName)
	if raw == "" {
		return nil, false
	}
	var current SessionPayload
	if !DecryptPayload(raw, m.cfg.SessionSecret, &current) || current.SessionID == "" || current.AccessToken == "" {
		return nil, true
	}
	next, refreshed, isExpired := m.oidc.RefreshSessionIfNeeded(c.RequestCtx(), current)
	isSecure := isSecureRequest(c, m.cfg.IsProd)
	if refreshed && next != nil {
		if err := setSessionCookies(c, *next, m.cfg.SessionSecret, isSecure); err != nil {
			log.Printf("[platformauth] Failed to persist refreshed session cookie: %v", err)
		}
	} else if isExpired {
		clearSessionCookies(c, isSecure)
	}
	return next, isExpired
}

func (m *Module) handleSession(c fiber.Ctx) error {
	noStore(c)
	session, _ := m.readAndRefreshSession(c)
	if session == nil {
		return c.Status(fiber.StatusOK).JSON(fiber.Map{
			"isAuthenticated": false,
			"user":            nil,
		})
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"isAuthenticated": true,
		"user":            session.User,
	})
}

func (m *Module) handleGetToken(c fiber.Ctx) error {
	noStore(c)
	session, _ := m.readAndRefreshSession(c)
	if session == nil || session.AccessToken == "" {
		return c.Status(fiber.StatusUnauthorized).SendString("Unauthorized")
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"tokenJWT": session.AccessToken,
	})
}

func (m *Module) handleLogout(c fiber.Ctx) error {
	noStore(c)
	if !m.checkCSRF(c) {
		return nil
	}

	var body struct {
		Redirect string `json:"redirect"`
	}
	_ = c.Bind().JSON(&body)
	fallback := ValidateSafeRedirect(body.Redirect)
	redirectURL := fallback

	isSecure := isSecureRequest(c, m.cfg.IsProd)
	raw := readChunkedCookie(c, sessionCookieName)
	var session SessionPayload
	hasSession := raw != "" && m.cfg.IsOIDCReady() && DecryptPayload(raw, m.cfg.SessionSecret, &session)

	if m.cfg.IsOIDCReady() {
		if disc, err := m.oidc.Discover(c.RequestCtx()); err == nil {
			if hasSession && session.RefreshToken != "" {
				m.oidc.RevokeToken(c.RequestCtx(), disc, session.RefreshToken)
			}
			if disc.EndSessionEndpoint != "" {
				if endURL, err := url.Parse(disc.EndSessionEndpoint); err == nil {
					q := endURL.Query()
					q.Set("client_id", m.cfg.ClientID)
					q.Set("post_logout_redirect_uri", m.cfg.PostLogoutRedirectURI)
					endURL.RawQuery = q.Encode()
					redirectURL = endURL.String()
				}
			}
		}
	}

	clearSessionCookies(c, isSecure)
	clearSingleCookie(c, loginFlowCookieName, isSecure)
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"redirectUrl": redirectURL,
	})
}

func (m *Module) handleContext(c fiber.Ctx) error {
	noStore(c)
	return c.Status(fiber.StatusOK).JSON(m.login.GetLoginContext(c.RequestCtx(), c.Query("authRequest")))
}

func (m *Module) handlePasswordLogin(c fiber.Ctx) error {
	noStore(c)
	if !m.checkCSRF(c) || !m.requireOIDCReady(c) {
		return nil
	}
	var req struct {
		Email         string `json:"email"`
		Password      string `json:"password"`
		AuthRequestID string `json:"authRequestId"`
	}
	if err := c.Bind().JSON(&req); err != nil {
		return writeLoginErr(c, &LoginError{Code: "invalid_credentials", Message: "Invalid request payload.", Status: fiber.StatusBadRequest})
	}
	if !isValidEmail(req.Email) || req.Password == "" {
		return writeLoginErr(c, &LoginError{Code: "invalid_credentials", Message: "Enter a valid email and password.", Status: fiber.StatusBadRequest})
	}

	result, err := m.login.SignInWithPassword(c.RequestCtx(), req.Email, req.Password, req.AuthRequestID)
	if err != nil {
		return writeAnyLoginErr(c, err, "auth_failed", "Could not complete sign-in.")
	}

	isSecure := isSecureRequest(c, m.cfg.IsProd)
	if result.MFARequired {
		if err := setSingleEncryptedCookie(c, loginFlowCookieName, LoginFlowPayload{
			AuthRequestID:       req.AuthRequestID,
			PendingSessionID:    result.SessionID,
			PendingSessionToken: result.SessionToken,
			PendingUserID:       result.UserID,
			CreatedAt:           time.Now().UnixMilli(),
		}, m.cfg.SessionSecret, loginFlowMaxAgeSeconds, isSecure); err != nil {
			return writeLoginErr(c, &LoginError{Code: "auth_failed", Message: "Could not start verification step.", Status: fiber.StatusInternalServerError})
		}
		return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "mfa_required"})
	}

	clearSingleCookie(c, loginFlowCookieName, isSecure)
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":      "redirect",
		"redirectUrl": result.RedirectURL,
	})
}

func (m *Module) handleMFA(c fiber.Ctx) error {
	noStore(c)
	if !m.checkCSRF(c) || !m.requireOIDCReady(c) {
		return nil
	}
	var flow LoginFlowPayload
	if !DecryptPayload(c.Cookies(loginFlowCookieName), m.cfg.SessionSecret, &flow) ||
		flow.PendingSessionID == "" || flow.PendingSessionToken == "" ||
		time.Now().UnixMilli()-flow.CreatedAt > loginFlowMaxAgeSeconds*1000 {
		return writeLoginErr(c, &LoginError{Code: "mfa_failed", Message: "Your sign-in session expired. Please sign in again.", Status: fiber.StatusUnauthorized})
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := c.Bind().JSON(&req); err != nil || !isSixDigits(strings.TrimSpace(req.Code)) {
		return writeLoginErr(c, &LoginError{Code: "mfa_failed", Message: "Enter the 6-digit authenticator code.", Status: fiber.StatusBadRequest})
	}
	redirectURL, err := m.login.VerifyTOTPAndFinalize(c.RequestCtx(), flow.PendingSessionID, flow.PendingSessionToken, req.Code, flow.AuthRequestID)
	if err != nil {
		return writeAnyLoginErr(c, err, "mfa_failed", "Could not verify code.")
	}
	clearSingleCookie(c, loginFlowCookieName, isSecureRequest(c, m.cfg.IsProd))
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":      "redirect",
		"redirectUrl": redirectURL,
	})
}

func (m *Module) handleRegister(c fiber.Ctx) error {
	noStore(c)
	if !m.checkCSRF(c) || !m.requireOIDCReady(c) {
		return nil
	}
	var req struct {
		FirstName     string `json:"firstName"`
		LastName      string `json:"lastName"`
		Email         string `json:"email"`
		Password      string `json:"password"`
		AuthRequestID string `json:"authRequestId"`
	}
	if err := c.Bind().JSON(&req); err != nil {
		return writeLoginErr(c, &LoginError{Code: "auth_failed", Message: "Invalid request payload.", Status: fiber.StatusBadRequest})
	}
	if strings.TrimSpace(req.FirstName) == "" || strings.TrimSpace(req.LastName) == "" || !isValidEmail(req.Email) {
		return writeLoginErr(c, &LoginError{Code: "auth_failed", Message: "Please fill in your name and a valid email.", Status: fiber.StatusBadRequest})
	}
	userID, email, err := m.login.RegisterHumanUser(c.RequestCtx(), req.FirstName, req.LastName, req.Email, req.Password)
	if err != nil {
		return writeAnyLoginErr(c, err, "auth_failed", "Could not create account.")
	}
	_ = setSingleEncryptedCookie(c, loginFlowCookieName, LoginFlowPayload{
		AuthRequestID:       req.AuthRequestID,
		PendingVerifyUserID: userID,
		PendingVerifyEmail:  email,
		CreatedAt:           time.Now().UnixMilli(),
	}, m.cfg.SessionSecret, loginFlowMaxAgeSeconds, isSecureRequest(c, m.cfg.IsProd))
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"status": "verify_email",
		"userId": userID,
		"email":  email,
	})
}

func (m *Module) handleVerifyEmail(c fiber.Ctx) error {
	noStore(c)
	if !m.checkCSRF(c) || !m.requireOIDCReady(c) {
		return nil
	}
	var req struct {
		Action string `json:"action"`
		UserID string `json:"userId"`
		Code   string `json:"code"`
	}
	if err := c.Bind().JSON(&req); err != nil {
		return writeLoginErr(c, &LoginError{Code: "invalid_code", Message: "Invalid request payload.", Status: fiber.StatusBadRequest})
	}
	var flow LoginFlowPayload
	if raw := c.Cookies(loginFlowCookieName); raw != "" {
		DecryptPayload(raw, m.cfg.SessionSecret, &flow)
	}
	userID := strings.TrimSpace(req.UserID)
	if userID == "" {
		userID = flow.PendingVerifyUserID
	}
	if userID == "" {
		return writeLoginErr(c, &LoginError{Code: "invalid_code", Message: "Missing verification context. Open the link from your email.", Status: fiber.StatusBadRequest})
	}

	if req.Action == "resend" {
		if err := m.login.ResendEmailVerification(c.RequestCtx(), userID); err != nil {
			return writeAnyLoginErr(c, err, "auth_failed", "Could not resend verification code.")
		}
		return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "resent"})
	}
	if req.Action != "verify" || len(strings.TrimSpace(req.Code)) < 4 {
		return writeLoginErr(c, &LoginError{Code: "invalid_code", Message: "Enter the verification code.", Status: fiber.StatusBadRequest})
	}
	if err := m.login.VerifyUserEmail(c.RequestCtx(), userID, req.Code); err != nil {
		return writeAnyLoginErr(c, err, "invalid_code", "Could not verify email.")
	}
	clearSingleCookie(c, loginFlowCookieName, isSecureRequest(c, m.cfg.IsProd))
	target := "/sign-in?verified=1"
	if flow.AuthRequestID != "" {
		target = "/login?authRequest=" + url.QueryEscape(flow.AuthRequestID) + "&verified=1"
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":      "verified",
		"redirectUrl": target,
	})
}

func (m *Module) handleForgotPassword(c fiber.Ctx) error {
	noStore(c)
	if !m.checkCSRF(c) {
		return nil
	}
	if !m.cfg.IsCustomLoginEnabled() {
		return writeLoginErr(c, &LoginError{Code: "login_unavailable", Message: "Password reset is not configured yet.", Status: fiber.StatusServiceUnavailable})
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := c.Bind().JSON(&req); err != nil || !isValidEmail(req.Email) {
		return writeLoginErr(c, &LoginError{Code: "auth_failed", Message: "Enter a valid email address.", Status: fiber.StatusBadRequest})
	}
	if err := m.login.RequestPasswordReset(c.RequestCtx(), req.Email); err != nil {
		log.Printf("[platformauth/forgot-password] Reset request failed: %v", err)
	}
	// Always respond identically to avoid revealing whether an account exists.
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "sent"})
}

func (m *Module) handleResetPassword(c fiber.Ctx) error {
	noStore(c)
	if !m.checkCSRF(c) || !m.requireOIDCReady(c) {
		return nil
	}
	var req struct {
		UserID      string `json:"userId"`
		Code        string `json:"code"`
		NewPassword string `json:"newPassword"`
	}
	if err := c.Bind().JSON(&req); err != nil || strings.TrimSpace(req.UserID) == "" || len(strings.TrimSpace(req.Code)) < 4 {
		return writeLoginErr(c, &LoginError{Code: "invalid_code", Message: "Missing reset code or user information.", Status: fiber.StatusBadRequest})
	}
	if err := m.login.CompletePasswordReset(c.RequestCtx(), req.UserID, req.Code, req.NewPassword); err != nil {
		return writeAnyLoginErr(c, err, "auth_failed", "Could not reset password.")
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":      "reset",
		"redirectUrl": "/sign-in?reset=1",
	})
}

func (m *Module) handleIdpStart(c fiber.Ctx) error {
	noStore(c)
	idpID := strings.TrimSpace(c.Query("idpId"))
	if idpID == "" || !m.cfg.IsCustomLoginEnabled() {
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=oauth_error")
	}
	authURL, err := m.login.StartExternalIdpIntent(c.RequestCtx(), idpID)
	if err != nil {
		code := "login_unavailable"
		var le *LoginError
		if errors.As(err, &le) {
			code = le.Code
		}
		return c.Redirect().Status(fiber.StatusFound).To(m.cfg.EditorBaseURL + "/sign-in?error=" + url.QueryEscape(code))
	}
	_ = setSingleEncryptedCookie(c, loginFlowCookieName, LoginFlowPayload{
		AuthRequestID: strings.TrimSpace(c.Query("authRequest")),
		PendingIdpID:  idpID,
		CreatedAt:     time.Now().UnixMilli(),
	}, m.cfg.SessionSecret, loginFlowMaxAgeSeconds, isSecureRequest(c, m.cfg.IsProd))
	return c.Redirect().Status(fiber.StatusFound).To(authURL)
}

func (m *Module) handleIdpCallback(c fiber.Ctx) error {
	noStore(c)
	idpIntentID := strings.TrimSpace(c.Query("id"))
	idpIntentToken := strings.TrimSpace(c.Query("token"))
	if idpIntentID == "" || idpIntentToken == "" || !m.cfg.IsCustomLoginEnabled() {
		return m.redirectWithClearLoginFlow(c, m.cfg.EditorBaseURL+"/sign-in?error=oauth_error")
	}
	var flow LoginFlowPayload
	if raw := c.Cookies(loginFlowCookieName); raw != "" {
		DecryptPayload(raw, m.cfg.SessionSecret, &flow)
	}
	redirectURL, err := m.login.CompleteExternalIdpIntent(c.RequestCtx(), idpIntentID, idpIntentToken, flow.AuthRequestID)
	if err != nil {
		code := "auth_failed"
		var le *LoginError
		if errors.As(err, &le) {
			code = le.Code
		}
		log.Printf("[platformauth/idp/callback] External sign-in failed code=%s: %v", code, err)
		return m.redirectWithClearLoginFlow(c, m.cfg.EditorBaseURL+"/sign-in?error="+url.QueryEscape(code))
	}
	if strings.HasPrefix(redirectURL, "/") {
		redirectURL = m.cfg.EditorBaseURL + redirectURL
	}
	return m.redirectWithClearLoginFlow(c, redirectURL)
}

func writeLoginErr(c fiber.Ctx, err *LoginError) error {
	return c.Status(err.Status).JSON(fiber.Map{
		"code":  err.Code,
		"error": err.Message,
	})
}

func writeAnyLoginErr(c fiber.Ctx, err error, fallbackCode, fallbackMsg string) error {
	var le *LoginError
	if errors.As(err, &le) {
		return writeLoginErr(c, le)
	}
	log.Printf("[platformauth] Unexpected error: %v", err)
	return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
		"code":  fallbackCode,
		"error": fallbackMsg,
	})
}

func isValidEmail(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	addr, err := mail.ParseAddress(trimmed)
	return err == nil && strings.EqualFold(addr.Address, trimmed)
}

func isSixDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
