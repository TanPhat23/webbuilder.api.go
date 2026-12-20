package platformauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"my-go-app/internal/auth"
)

const (
	oidcDiscoveryTTL = 10 * time.Minute
	oidcHTTPTimeout  = 10 * time.Second
	revokeTimeout    = 5 * time.Second
	refreshLeewayMS  = int64(60_000)
	maxOIDCBodyBytes = 1 << 20
)

// OIDCDiscovery holds the endpoints loaded from /.well-known/openid-configuration.
type OIDCDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
	RevocationEndpoint    string `json:"revocation_endpoint"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
}

// OIDCTokenResponse is returned by /oauth/v2/token.
type OIDCTokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// IDTokenClaims contains verified OIDC ID token claims.
type IDTokenClaims struct {
	Subject           string
	Email             string
	EmailVerified     bool
	HasEmailVerified  bool
	GivenName         string
	FamilyName        string
	Name              string
	PreferredUsername string
	Picture           string
}

type discoveryEntry struct {
	value     OIDCDiscovery
	expiresAt time.Time
}

type refreshFlight struct {
	done    chan struct{}
	session *SessionPayload
	err     error
}

// OIDCClient manages Zitadel OIDC discovery, token exchange, refresh rotation,
// revocation, and ID token verification.
type OIDCClient struct {
	cfg        Config
	httpClient *http.Client
	now        func() time.Time

	discMu sync.RWMutex
	disc   *discoveryEntry

	jwksMu   sync.Mutex
	jwksByID map[string]*auth.ZitadelVerifier

	refreshMu      sync.Mutex
	refreshFlights map[string]*refreshFlight
}

// NewOIDCClient constructs a new OIDCClient.
func NewOIDCClient(cfg Config, httpClient *http.Client) *OIDCClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: oidcHTTPTimeout}
	}
	return &OIDCClient{
		cfg:            cfg,
		httpClient:     httpClient,
		now:            time.Now,
		jwksByID:       make(map[string]*auth.ZitadelVerifier),
		refreshFlights: make(map[string]*refreshFlight),
	}
}

func generateRandomToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func generatePKCEPair() (verifier, challenge string, err error) {
	verifier, err = generateRandomToken(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// Discover fetches and caches the Zitadel OIDC discovery document.
func (c *OIDCClient) Discover(ctx context.Context) (OIDCDiscovery, error) {
	now := c.now()
	c.discMu.RLock()
	if c.disc != nil && c.disc.expiresAt.After(now) {
		val := c.disc.value
		c.discMu.RUnlock()
		return val, nil
	}
	c.discMu.RUnlock()

	issuer := strings.TrimRight(c.cfg.Issuer, "/")
	if issuer == "" {
		return OIDCDiscovery{}, errors.New("ZITADEL_ISSUER is not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return OIDCDiscovery{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return OIDCDiscovery{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OIDCDiscovery{}, fmt.Errorf("OIDC discovery failed with status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCBodyBytes))
	if err != nil {
		return OIDCDiscovery{}, err
	}
	var doc OIDCDiscovery
	if err := json.Unmarshal(body, &doc); err != nil {
		return OIDCDiscovery{}, err
	}
	if strings.TrimRight(doc.Issuer, "/") != issuer {
		return OIDCDiscovery{}, errors.New("OIDC discovery issuer mismatch")
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return OIDCDiscovery{}, errors.New("OIDC discovery missing required endpoints")
	}

	c.discMu.Lock()
	c.disc = &discoveryEntry{value: doc, expiresAt: now.Add(oidcDiscoveryTTL)}
	c.discMu.Unlock()
	return doc, nil
}

func (c *OIDCClient) applyClientAuth(req *http.Request, form url.Values) {
	if c.cfg.ClientSecret != "" {
		creds := url.QueryEscape(c.cfg.ClientID) + ":" + url.QueryEscape(c.cfg.ClientSecret)
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(creds)))
		return
	}
	form.Set("client_id", c.cfg.ClientID)
}

// ExchangeCode exchanges an authorization code + PKCE verifier for OIDC tokens.
func (c *OIDCClient) ExchangeCode(ctx context.Context, disc OIDCDiscovery, code, codeVerifier string) (OIDCTokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.cfg.RedirectURI)
	form.Set("code_verifier", codeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, disc.TokenEndpoint, nil)
	if err != nil {
		return OIDCTokenResponse{}, err
	}
	c.applyClientAuth(req, form)
	req.Body = io.NopCloser(strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	return c.doTokenRequest(req, "token exchange")
}

// RefreshTokens exchanges a refresh_token for a fresh access/refresh token pair.
func (c *OIDCClient) RefreshTokens(ctx context.Context, disc OIDCDiscovery, refreshToken string) (OIDCTokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, disc.TokenEndpoint, nil)
	if err != nil {
		return OIDCTokenResponse{}, err
	}
	c.applyClientAuth(req, form)
	req.Body = io.NopCloser(strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	return c.doTokenRequest(req, "token refresh")
}

func (c *OIDCClient) doTokenRequest(req *http.Request, label string) (OIDCTokenResponse, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return OIDCTokenResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OIDCTokenResponse{}, fmt.Errorf("%s failed with status %d", label, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCBodyBytes))
	if err != nil {
		return OIDCTokenResponse{}, err
	}
	var out OIDCTokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return OIDCTokenResponse{}, err
	}
	if out.AccessToken == "" || out.ExpiresIn <= 0 {
		return OIDCTokenResponse{}, fmt.Errorf("%s returned invalid token payload", label)
	}
	return out, nil
}

// RevokeToken performs best-effort RFC 7009 refresh-token revocation.
func (c *OIDCClient) RevokeToken(ctx context.Context, disc OIDCDiscovery, token string) {
	if disc.RevocationEndpoint == "" || token == "" {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, revokeTimeout)
	defer cancel()

	form := url.Values{}
	form.Set("token", token)
	form.Set("token_type_hint", "refresh_token")

	req, err := http.NewRequestWithContext(rctx, http.MethodPost, disc.RevocationEndpoint, nil)
	if err != nil {
		return
	}
	c.applyClientAuth(req, form)
	req.Body = io.NopCloser(strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
}

// VerifyIDToken validates the OIDC ID token signature, issuer, clientId audience,
// expiration, subject, and nonce using the cached Zitadel JWKS verifier.
func (c *OIDCClient) VerifyIDToken(ctx context.Context, idToken, expectedNonce, jwksURI string) (IDTokenClaims, error) {
	if idToken == "" {
		return IDTokenClaims{}, errors.New("ID token is empty")
	}
	verifier, err := c.getIDTokenVerifier(jwksURI)
	if err != nil {
		return IDTokenClaims{}, err
	}
	verified, err := verifier.Verify(ctx, idToken)
	if err != nil {
		return IDTokenClaims{}, err
	}

	// Verify nonce claim (and ensure non-empty) from the already signature-verified JWT payload.
	parser := jwt.NewParser()
	claimsMap := jwt.MapClaims{}
	if _, _, err := parser.ParseUnverified(idToken, claimsMap); err != nil {
		return IDTokenClaims{}, errors.New("failed to parse ID token claims")
	}
	rawNonce, ok := claimsMap["nonce"].(string)
	if !ok || rawNonce == "" || !timingSafeEqualStrings(rawNonce, expectedNonce) {
		return IDTokenClaims{}, errors.New("ID token nonce mismatch")
	}

	prefUser, _ := claimsMap["preferred_username"].(string)
	return IDTokenClaims{
		Subject:           verified.Subject,
		Email:             verified.Email,
		EmailVerified:     verified.EmailVerified,
		HasEmailVerified:  verified.HasEmailVerified,
		GivenName:         verified.GivenName,
		FamilyName:        verified.FamilyName,
		Name:              verified.Name,
		PreferredUsername: prefUser,
		Picture:           verified.Picture,
	}, nil
}

func (c *OIDCClient) getIDTokenVerifier(jwksURI string) (*auth.ZitadelVerifier, error) {
	c.jwksMu.Lock()
	defer c.jwksMu.Unlock()
	if v, ok := c.jwksByID[jwksURI]; ok {
		return v, nil
	}
	v, err := auth.NewZitadelVerifier(
		auth.Config{
			Issuer:    c.cfg.Issuer,
			Audiences: []string{c.cfg.ClientID},
			JWKSURL:   jwksURI,
		},
		auth.WithHTTPClient(c.httpClient),
		auth.WithClock(c.now),
	)
	if err != nil {
		return nil, err
	}
	c.jwksByID[jwksURI] = v
	return v, nil
}

// RefreshSessionIfNeeded returns the active session, rotating tokens once per
// concurrent sessionId when near expiration.
func (c *OIDCClient) RefreshSessionIfNeeded(ctx context.Context, current SessionPayload) (session *SessionPayload, refreshed, expired bool) {
	nowMS := c.now().UnixMilli()
	if current.ExpiresAt-nowMS > refreshLeewayMS {
		copy := current
		return &copy, false, false
	}
	if current.RefreshToken == "" {
		return nil, false, true
	}

	c.refreshMu.Lock()
	if flight, ok := c.refreshFlights[current.SessionID]; ok {
		c.refreshMu.Unlock()
		<-flight.done
		if flight.err != nil || flight.session == nil {
			return nil, false, true
		}
		copy := *flight.session
		return &copy, true, false
	}
	flight := &refreshFlight{done: make(chan struct{})}
	c.refreshFlights[current.SessionID] = flight
	c.refreshMu.Unlock()

	defer func() {
		c.refreshMu.Lock()
		delete(c.refreshFlights, current.SessionID)
		c.refreshMu.Unlock()
		close(flight.done)
	}()

	disc, err := c.Discover(ctx)
	if err != nil {
		flight.err = err
		return nil, false, true
	}
	tokens, err := c.RefreshTokens(ctx, disc, current.RefreshToken)
	if err != nil {
		flight.err = err
		return nil, false, true
	}
	next := current
	next.AccessToken = tokens.AccessToken
	if tokens.RefreshToken != "" {
		next.RefreshToken = tokens.RefreshToken
	}
	next.ExpiresAt = c.now().UnixMilli() + tokens.ExpiresIn*1000
	flight.session = &next
	return &next, true, false
}
