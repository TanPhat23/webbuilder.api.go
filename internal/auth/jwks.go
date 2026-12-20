package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	defaultJWKSRefreshTTL  = time.Hour
	defaultMinRefreshGap   = 15 * time.Second
	defaultClockSkewLeeway = 30 * time.Second
	defaultHTTPTimeout     = 5 * time.Second
	maxJWKSResponseBytes   = 1 << 20 // 1 MiB
	maxBearerTokenBytes    = 16 * 1024
	maxKIDLength           = 256
)

var allowedJWTAlgs = map[string]struct{}{
	"RS256": {},
	"ES256": {},
	"EdDSA": {},
}

var allowedJWTAlgList = []string{"RS256", "ES256", "EdDSA"}

// VerifierOption customizes a ZitadelVerifier.
type VerifierOption func(*ZitadelVerifier)

// WithHTTPClient overrides the HTTP client used to fetch JWKS documents.
func WithHTTPClient(client *http.Client) VerifierOption {
	return func(v *ZitadelVerifier) {
		if client != nil {
			v.httpClient = client
		}
	}
}

// WithRefreshTTL overrides the maximum age of cached JWKS keys.
func WithRefreshTTL(d time.Duration) VerifierOption {
	return func(v *ZitadelVerifier) {
		if d > 0 {
			v.refreshTTL = d
		}
	}
}

// WithMinRefreshInterval overrides the minimum cooldown between JWKS refresh requests.
func WithMinRefreshInterval(d time.Duration) VerifierOption {
	return func(v *ZitadelVerifier) {
		if d >= 0 {
			v.minRefreshGap = d
		}
	}
}

// WithClock overrides the clock used for JWKS cache TTL checks and JWT validation.
func WithClock(now func() time.Time) VerifierOption {
	return func(v *ZitadelVerifier) {
		if now != nil {
			v.now = now
		}
	}
}

type cachedKey struct {
	kid string
	alg string
	pub any
}

type jwkDocument struct {
	Keys []jwkEntry `json:"keys"`
}

type jwkEntry struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	// RSA fields
	N string `json:"n"`
	E string `json:"e"`
	// EC / OKP fields
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type zitadelRawClaims struct {
	jwt.RegisteredClaims
	Email         string `json:"email"`
	EmailVerified *bool  `json:"email_verified"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
}

// ZitadelVerifier verifies Zitadel OIDC JWTs against a cached, rate-limited JWKS endpoint.
type ZitadelVerifier struct {
	issuer        string
	audiences     map[string]struct{}
	jwksURL       string
	httpClient    *http.Client
	refreshTTL    time.Duration
	minRefreshGap time.Duration
	now           func() time.Time

	mu           sync.RWMutex
	keysByKID    map[string]cachedKey
	keys         []cachedKey
	lastFetch    time.Time
	lastAttempt  time.Time
	refreshInFly chan struct{}
}

// NewZitadelVerifier constructs a ZitadelVerifier from cfg.
func NewZitadelVerifier(cfg Config, opts ...VerifierOption) (*ZitadelVerifier, error) {
	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if issuer == "" {
		return nil, errors.New("zitadel issuer is required")
	}
	jwksURL := strings.TrimSpace(cfg.JWKSURL)
	if jwksURL == "" {
		jwksURL = issuer + "/oauth/v2/keys"
	}
	audSet := make(map[string]struct{}, len(cfg.Audiences))
	for _, aud := range cfg.Audiences {
		if trimmed := strings.TrimSpace(aud); trimmed != "" {
			audSet[trimmed] = struct{}{}
		}
	}

	v := &ZitadelVerifier{
		issuer:        issuer,
		audiences:     audSet,
		jwksURL:       jwksURL,
		httpClient:    &http.Client{Timeout: defaultHTTPTimeout, CheckRedirect: rejectRedirect},
		refreshTTL:    defaultJWKSRefreshTTL,
		minRefreshGap: defaultMinRefreshGap,
		now:           time.Now,
		keysByKID:     make(map[string]cachedKey),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(v)
		}
	}
	return v, nil
}

func rejectRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// Verify parses and strictly validates a bearer JWT against cached JWKS keys.
func (v *ZitadelVerifier) Verify(ctx context.Context, rawToken string) (*Claims, error) {
	if v == nil {
		return nil, fmt.Errorf("%w: verifier not configured", ErrInvalidToken)
	}
	if len(v.audiences) == 0 {
		return nil, fmt.Errorf("%w: audience allowlist not configured", ErrInvalidToken)
	}
	if rawToken == "" || len(rawToken) > maxBearerTokenBytes {
		return nil, fmt.Errorf("%w: token size invalid", ErrInvalidToken)
	}

	var peekClaims zitadelRawClaims
	parser := jwt.NewParser(jwt.WithValidMethods(allowedJWTAlgList))
	unverified, _, err := parser.ParseUnverified(rawToken, &peekClaims)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed jwt", ErrInvalidToken)
	}
	alg, _ := unverified.Header["alg"].(string)
	if _, ok := allowedJWTAlgs[alg]; !ok {
		return nil, fmt.Errorf("%w: unsupported alg", ErrInvalidToken)
	}
	kid, _ := unverified.Header["kid"].(string)
	if len(kid) > maxKIDLength {
		return nil, fmt.Errorf("%w: invalid kid", ErrInvalidToken)
	}

	pubKey, err := v.resolveKey(ctx, alg, kid)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}

	var parsed zitadelRawClaims
	tok, err := jwt.ParseWithClaims(
		rawToken,
		&parsed,
		func(t *jwt.Token) (any, error) {
			if t.Method == nil || t.Method.Alg() != alg {
				return nil, errors.New("unexpected signing method")
			}
			return pubKey, nil
		},
		jwt.WithValidMethods(allowedJWTAlgList),
		jwt.WithIssuer(v.issuer),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(defaultClockSkewLeeway),
		jwt.WithTimeFunc(v.now),
	)
	if err != nil || !tok.Valid {
		return nil, fmt.Errorf("%w: signature or claim check failed", ErrInvalidToken)
	}
	if strings.TrimSpace(parsed.Subject) == "" {
		return nil, fmt.Errorf("%w: missing sub claim", ErrInvalidToken)
	}
	if !v.hasAllowedAudience(parsed.Audience) {
		return nil, fmt.Errorf("%w: invalid aud claim", ErrInvalidToken)
	}
	if parsed.ExpiresAt == nil {
		return nil, fmt.Errorf("%w: missing exp claim", ErrInvalidToken)
	}

	out := &Claims{
		Subject:    strings.TrimSpace(parsed.Subject),
		Issuer:     parsed.Issuer,
		Audiences:  []string(parsed.Audience),
		ExpiresAt:  parsed.ExpiresAt.Time,
		Email:      strings.TrimSpace(parsed.Email),
		GivenName:  strings.TrimSpace(parsed.GivenName),
		FamilyName: strings.TrimSpace(parsed.FamilyName),
		Name:       strings.TrimSpace(parsed.Name),
		Picture:    strings.TrimSpace(parsed.Picture),
	}
	if parsed.EmailVerified != nil {
		out.HasEmailVerified = true
		out.EmailVerified = *parsed.EmailVerified
	}
	return out, nil
}

func (v *ZitadelVerifier) hasAllowedAudience(auds jwt.ClaimStrings) bool {
	for _, aud := range auds {
		if _, ok := v.audiences[strings.TrimSpace(aud)]; ok {
			return true
		}
	}
	return false
}

func (v *ZitadelVerifier) resolveKey(ctx context.Context, alg, kid string) (any, error) {
	if pub, fresh, ok := v.lookupCachedKey(alg, kid); ok && fresh {
		return pub, nil
	} else if ok {
		// Cache is stale; try a best-effort refresh, falling back to existing key on transient failure.
		if err := v.refreshIfAllowed(ctx, false); err == nil {
			if refreshed, _, found := v.lookupCachedKey(alg, kid); found {
				return refreshed, nil
			}
		}
		return pub, nil
	}

	if err := v.refreshIfAllowed(ctx, kid != ""); err != nil {
		return nil, err
	}
	if pub, _, ok := v.lookupCachedKey(alg, kid); ok {
		return pub, nil
	}
	return nil, errors.New("signing key not found")
}

func (v *ZitadelVerifier) lookupCachedKey(alg, kid string) (pub any, fresh bool, ok bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	if len(v.keys) == 0 {
		return nil, false, false
	}
	fresh = v.now().Sub(v.lastFetch) < v.refreshTTL

	if kid != "" {
		entry, exists := v.keysByKID[kid]
		if !exists {
			return nil, fresh, false
		}
		if !keyMatchesAlg(entry, alg) {
			return nil, fresh, false
		}
		return entry.pub, fresh, true
	}

	var matched cachedKey
	count := 0
	for _, entry := range v.keys {
		if keyMatchesAlg(entry, alg) {
			matched = entry
			count++
		}
	}
	if count != 1 {
		return nil, fresh, false
	}
	return matched.pub, fresh, true
}

func (v *ZitadelVerifier) refreshIfAllowed(ctx context.Context, force bool) error {
	for {
		v.mu.Lock()
		if v.refreshInFly != nil {
			ch := v.refreshInFly
			v.mu.Unlock()
			select {
			case <-ch:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		now := v.now()
		hasCache := !v.lastFetch.IsZero()
		if !force && hasCache && now.Sub(v.lastFetch) < v.refreshTTL {
			v.mu.Unlock()
			return nil
		}
		if !v.lastAttempt.IsZero() && now.Sub(v.lastAttempt) < v.minRefreshGap {
			v.mu.Unlock()
			return errors.New("jwks refresh rate limited")
		}
		done := make(chan struct{})
		v.refreshInFly = done
		v.lastAttempt = now
		v.mu.Unlock()

		keys, byKID, err := v.fetchJWKS(ctx)

		v.mu.Lock()
		if err == nil {
			v.keys = keys
			v.keysByKID = byKID
			v.lastFetch = v.now()
		}
		v.refreshInFly = nil
		close(done)
		v.mu.Unlock()

		return err
	}
}

func (v *ZitadelVerifier) fetchJWKS(ctx context.Context) ([]cachedKey, map[string]cachedKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("build jwks request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, nil, errors.New("failed to fetch jwks")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("jwks returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSResponseBytes+1))
	if err != nil || len(body) > maxJWKSResponseBytes {
		return nil, nil, errors.New("invalid jwks response size")
	}

	var doc jwkDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, nil, errors.New("invalid jwks json")
	}

	keys := make([]cachedKey, 0, len(doc.Keys))
	byKID := make(map[string]cachedKey, len(doc.Keys))
	for _, entry := range doc.Keys {
		if entry.Use != "" && entry.Use != "sig" {
			continue
		}
		if entry.Alg != "" {
			if _, ok := allowedJWTAlgs[entry.Alg]; !ok {
				continue
			}
		}
		pub, ok := parseJWKPublicKey(entry)
		if !ok {
			continue
		}
		ck := cachedKey{kid: entry.Kid, alg: entry.Alg, pub: pub}
		keys = append(keys, ck)
		if entry.Kid != "" {
			byKID[entry.Kid] = ck
		}
	}
	if len(keys) == 0 {
		return nil, nil, errors.New("jwks contained no supported signing keys")
	}
	return keys, byKID, nil
}

func parseJWKPublicKey(entry jwkEntry) (any, bool) {
	switch entry.Kty {
	case "RSA":
		nBytes, err := base64.RawURLEncoding.DecodeString(entry.N)
		if err != nil || len(nBytes) == 0 {
			return nil, false
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(entry.E)
		if err != nil || len(eBytes) == 0 {
			return nil, false
		}
		n := new(big.Int).SetBytes(nBytes)
		e := int(new(big.Int).SetBytes(eBytes).Int64())
		if e < 3 || n.BitLen() < 2048 || n.BitLen() > 8192 {
			return nil, false
		}
		return &rsa.PublicKey{N: n, E: e}, true

	case "EC":
		if entry.Crv != "P-256" {
			return nil, false
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
		if err != nil || len(xBytes) == 0 {
			return nil, false
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(entry.Y)
		if err != nil || len(yBytes) == 0 {
			return nil, false
		}
		x := new(big.Int).SetBytes(xBytes)
		y := new(big.Int).SetBytes(yBytes)
		curve := elliptic.P256()
		if !curve.IsOnCurve(x, y) {
			return nil, false
		}
		return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, true

	case "OKP":
		if entry.Crv != "Ed25519" {
			return nil, false
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(entry.X)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return nil, false
		}
		return ed25519.PublicKey(xBytes), true

	default:
		return nil, false
	}
}

func keyMatchesAlg(entry cachedKey, alg string) bool {
	if entry.alg != "" && entry.alg != alg {
		return false
	}
	switch alg {
	case "RS256":
		_, ok := entry.pub.(*rsa.PublicKey)
		return ok
	case "ES256":
		ec, ok := entry.pub.(*ecdsa.PublicKey)
		return ok && ec.Curve == elliptic.P256()
	case "EdDSA":
		_, ok := entry.pub.(ed25519.PublicKey)
		return ok
	default:
		return false
	}
}
