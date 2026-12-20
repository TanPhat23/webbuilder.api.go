package supabaseint

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"my-go-app/internal/models"
)

const (
	oauthStateAAD      = "supabase-oauth-state:v1"
	oauthStateTTL      = 10 * time.Minute
	tokenRefreshMargin = 60 * time.Second
)

type storedTokens struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

type oauthStatePayload struct {
	Nonce        string `json:"n"`
	UserID       string `json:"u"`
	CodeVerifier string `json:"v"`
	ReturnOrigin string `json:"o,omitempty"`
	ExpiresAt    int64  `json:"e"`
}

func tokenAAD(userID string) []byte {
	return []byte(providerName + ":" + userID)
}

func randomBase64URL(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Service) consumeNonce(nonce string, expiresAt time.Time) bool {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	now := s.now()
	for k, exp := range s.usedNonces {
		if now.After(exp) {
			delete(s.usedNonces, k)
		}
	}
	if _, seen := s.usedNonces[nonce]; seen {
		return false
	}
	s.usedNonces[nonce] = expiresAt
	return true
}

// AuthorizeURL generates a PKCE S256 + AEAD-sealed-state Supabase OAuth authorize URL.
func (s *Service) AuthorizeURL(userID, returnOrigin string) (string, error) {
	if !s.isAvailable() {
		return "", ErrUnavailable
	}
	verifier, err := randomBase64URL(32)
	if err != nil {
		return "", err
	}
	nonce, err := randomBase64URL(16)
	if err != nil {
		return "", err
	}
	payload := oauthStatePayload{
		Nonce:        nonce,
		UserID:       userID,
		CodeVerifier: verifier,
		ReturnOrigin: returnOrigin,
		ExpiresAt:    s.now().Add(oauthStateTTL).Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sealed, err := s.sealer.Seal(raw, []byte(oauthStateAAD))
	if err != nil {
		return "", err
	}
	state := base64.RawURLEncoding.EncodeToString(sealed)

	apiBase := strings.TrimRight(s.cfg.APIBaseURL, "/")
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	q := url.Values{}
	q.Set("client_id", s.cfg.ClientID)
	q.Set("redirect_uri", s.cfg.RedirectURL)
	q.Set("response_type", "code")
	q.Set("code_challenge", pkceS256(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	return apiBase + "/v1/oauth/authorize?" + q.Encode(), nil
}

// ParseStateOrigin extracts the verified returnOrigin from a sealed OAuth state, even if
// the user denied consent on Supabase's screen.
func (s *Service) ParseStateOrigin(state string) string {
	if !s.isAvailable() || strings.TrimSpace(state) == "" {
		return ""
	}
	sealed, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil {
		return ""
	}
	plain, err := s.sealer.Open(sealed, []byte(oauthStateAAD))
	if err != nil {
		return ""
	}
	var payload oauthStatePayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return ""
	}
	return payload.ReturnOrigin
}

// CompleteCallback verifies state, exchanges the authorization code for tokens, and stores them encrypted.
func (s *Service) CompleteCallback(ctx context.Context, code, state string) (CallbackOutcome, error) {
	if !s.isAvailable() {
		return CallbackOutcome{}, ErrUnavailable
	}
	if strings.TrimSpace(code) == "" || strings.TrimSpace(state) == "" {
		return CallbackOutcome{}, ErrInvalidState
	}
	sealed, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil {
		return CallbackOutcome{}, ErrInvalidState
	}
	plain, err := s.sealer.Open(sealed, []byte(oauthStateAAD))
	if err != nil {
		return CallbackOutcome{}, ErrInvalidState
	}
	var payload oauthStatePayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return CallbackOutcome{}, ErrInvalidState
	}
	expiresAt := time.Unix(payload.ExpiresAt, 0)
	if payload.UserID == "" || payload.CodeVerifier == "" || payload.Nonce == "" || s.now().After(expiresAt) {
		return CallbackOutcome{}, ErrInvalidState
	}
	if !s.consumeNonce(payload.Nonce, expiresAt) {
		return CallbackOutcome{}, ErrInvalidState
	}

	tok, err := s.api.ExchangeCode(ctx, code, payload.CodeVerifier, s.cfg.RedirectURL)
	if err != nil {
		return CallbackOutcome{ReturnOrigin: payload.ReturnOrigin}, err
	}

	handle := "Supabase"
	if orgs, orgErr := s.api.ListOrganizations(ctx, tok.AccessToken); orgErr == nil && len(orgs) > 0 {
		if name := strings.TrimSpace(orgs[0].Name); name != "" {
			handle = name
		}
	}

	if err := s.saveTokens(ctx, payload.UserID, tok, handle); err != nil {
		return CallbackOutcome{ReturnOrigin: payload.ReturnOrigin}, err
	}
	return CallbackOutcome{
		ReturnOrigin:  payload.ReturnOrigin,
		AccountHandle: handle,
	}, nil
}

func (s *Service) saveTokens(ctx context.Context, userID string, tok *TokenResponse, accountHandle string) error {
	ttl := time.Duration(tok.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	st := storedTokens{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    s.now().Add(ttl),
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	cipher, err := s.sealer.Seal(raw, tokenAAD(userID))
	if err != nil {
		return err
	}
	now := s.now()
	var handlePtr *string
	if strings.TrimSpace(accountHandle) != "" {
		h := strings.TrimSpace(accountHandle)
		handlePtr = &h
	}
	return s.store.Upsert(ctx, &models.UserIntegration{
		Id:            uuid.NewString(),
		UserId:        userID,
		Provider:      providerName,
		SecretCipher:  cipher,
		AccountHandle: handlePtr,
		CreatedAt:     now,
		UpdatedAt:     now,
	})
}

func (s *Service) validAccessToken(ctx context.Context, userID string) (string, error) {
	if !s.isAvailable() {
		return "", ErrUnavailable
	}
	rec, err := s.store.Get(ctx, userID, providerName)
	if err != nil {
		return "", err
	}
	if rec == nil || len(rec.SecretCipher) == 0 {
		return "", ErrNotConnected
	}
	plain, err := s.sealer.Open(rec.SecretCipher, tokenAAD(userID))
	if err != nil {
		return "", ErrTokenExpired
	}
	var st storedTokens
	if err := json.Unmarshal(plain, &st); err != nil || st.AccessToken == "" {
		return "", ErrTokenExpired
	}
	if s.now().Add(tokenRefreshMargin).Before(st.ExpiresAt) {
		return st.AccessToken, nil
	}
	if st.RefreshToken == "" {
		return "", ErrTokenExpired
	}
	refreshed, err := s.api.RefreshToken(ctx, st.RefreshToken)
	if err != nil {
		return "", err
	}
	if refreshed.RefreshToken == "" {
		refreshed.RefreshToken = st.RefreshToken
	}
	handle := ""
	if rec.AccountHandle != nil {
		handle = *rec.AccountHandle
	}
	if err := s.saveTokens(ctx, userID, refreshed, handle); err != nil {
		return "", err
	}
	return refreshed.AccessToken, nil
}
