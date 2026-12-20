package platformauth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/crypto/hkdf"
)

const (
	sessionCookieName      = "wb_session"
	oauthCookieName        = "wb_oauth"
	loginFlowCookieName    = "wb_login_flow"
	cookieChunkSize        = 3800
	maxCookieChunks        = 8
	sessionMaxAgeSeconds   = 7 * 24 * 60 * 60
	oauthMaxAgeSeconds     = 600
	loginFlowMaxAgeSeconds = 600
	envelopeVersion        = "v1"
	ivLengthBytes          = 12
	authTagLengthBytes     = 16
	maxPayloadChars        = 65536
)

var (
	hkdfSalt          = []byte("webbuilder-session-v1")
	hkdfInfo          = []byte("aes-256-gcm-cookie-key")
	encodedSlashTrick = regexp.MustCompile(`^/%(?:2f|5c)`)
)

// AuthUser mirrors the frontend AuthUser JSON shape used by AuthContext.tsx.
type AuthUser struct {
	ID        string `json:"id"`
	Sub       string `json:"sub"`
	Email     string `json:"email"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
	Username  string `json:"username"`
	Bio       string `json:"bio"`
	Address   string `json:"address"`
	ImageURL  string `json:"imageUrl"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// SessionPayload is stored encrypted in the HttpOnly wb_session cookie.
type SessionPayload struct {
	SessionID    string   `json:"sessionId"`
	AccessToken  string   `json:"accessToken"`
	RefreshToken string   `json:"refreshToken,omitempty"`
	ExpiresAt    int64    `json:"expiresAt"` // Unix milliseconds
	User         AuthUser `json:"user"`
}

// OAuthStatePayload is stored encrypted in wb_oauth during Authorization Code + PKCE.
type OAuthStatePayload struct {
	State        string `json:"state"`
	Nonce        string `json:"nonce"`
	CodeVerifier string `json:"codeVerifier"`
	Redirect     string `json:"redirect"`
	CreatedAt    int64  `json:"createdAt"` // Unix milliseconds
}

// LoginFlowPayload holds short-lived server-only Login V2 continuation state
// (pending MFA session token, email verification user ID, or external IdP authRequest).
type LoginFlowPayload struct {
	AuthRequestID       string `json:"authRequestId,omitempty"`
	PendingSessionID    string `json:"pendingSessionId,omitempty"`
	PendingSessionToken string `json:"pendingSessionToken,omitempty"`
	PendingUserID       string `json:"pendingUserId,omitempty"`
	PendingVerifyUserID string `json:"pendingVerifyUserId,omitempty"`
	PendingVerifyEmail  string `json:"pendingVerifyEmail,omitempty"`
	PendingIdpID        string `json:"pendingIdpId,omitempty"`
	CreatedAt           int64  `json:"createdAt"` // Unix milliseconds
}

func deriveAESKey(secret []byte) ([]byte, error) {
	if len(secret) < minSessionSecretBytes {
		return nil, errors.New("session secret must be at least 32 bytes")
	}
	r := hkdf.New(sha256.New, secret, hkdfSalt, hkdfInfo)
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

// EncryptPayload seals any JSON-serializable payload with HKDF-derived AES-256-GCM.
func EncryptPayload(payload any, secret []byte) (string, error) {
	key, err := deriveAESKey(secret)
	if err != nil {
		return "", err
	}
	plaintext, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, ivLengthBytes)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, plaintext, nil)
	if len(sealed) < authTagLengthBytes {
		return "", errors.New("invalid sealed ciphertext")
	}
	ct := sealed[:len(sealed)-authTagLengthBytes]
	tag := sealed[len(sealed)-authTagLengthBytes:]
	return strings.Join([]string{
		envelopeVersion,
		base64.RawURLEncoding.EncodeToString(iv),
		base64.RawURLEncoding.EncodeToString(tag),
		base64.RawURLEncoding.EncodeToString(ct),
	}, "."), nil
}

// DecryptPayload opens a v1.<iv>.<tag>.<ct> envelope into target.
func DecryptPayload(token string, secret []byte, target any) bool {
	if token == "" || len(token) > maxPayloadChars {
		return false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] != envelopeVersion {
		return false
	}
	iv, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(iv) != ivLengthBytes {
		return false
	}
	tag, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(tag) != authTagLengthBytes {
		return false
	}
	ct, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	key, err := deriveAESKey(secret)
	if err != nil {
		return false
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return false
	}
	combined := make([]byte, 0, len(ct)+len(tag))
	combined = append(combined, ct...)
	combined = append(combined, tag...)
	plaintext, err := gcm.Open(nil, iv, combined, nil)
	if err != nil {
		return false
	}
	return json.Unmarshal(plaintext, target) == nil
}

func timingSafeEqualStrings(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ValidateSafeRedirect guarantees a same-origin relative path starting with a single "/".
func ValidateSafeRedirect(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return "/"
	}
	if strings.HasPrefix(trimmed, "//") || strings.ContainsRune(trimmed, '\\') {
		return "/"
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "/"
		}
	}
	if encodedSlashTrick.MatchString(strings.ToLower(trimmed)) {
		return "/"
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || !strings.HasPrefix(parsed.Path, "/") || strings.HasPrefix(parsed.Path, "//") {
		return "/"
	}
	out := parsed.Path
	if parsed.RawQuery != "" {
		out += "?" + parsed.RawQuery
	}
	if parsed.Fragment != "" {
		out += "#" + parsed.Fragment
	}
	return out
}

func splitChunks(value string) []string {
	if len(value) <= cookieChunkSize {
		return []string{value}
	}
	chunks := make([]string, 0, (len(value)+cookieChunkSize-1)/cookieChunkSize)
	for off := 0; off < len(value); off += cookieChunkSize {
		end := off + cookieChunkSize
		if end > len(value) {
			end = len(value)
		}
		chunks = append(chunks, value[off:end])
	}
	return chunks
}

func readChunkedCookie(c fiber.Ctx, baseName string) string {
	if c.Cookies(baseName+".0") != "" {
		var b strings.Builder
		for i := 0; i < maxCookieChunks; i++ {
			part := c.Cookies(baseName + "." + strconv.Itoa(i))
			if part == "" {
				break
			}
			b.WriteString(part)
		}
		return b.String()
	}
	return c.Cookies(baseName)
}

func newCookie(name, value string, maxAge int, isSecure bool) *fiber.Cookie {
	if maxAge < 0 {
		maxAge = 0
	}
	cookie := &fiber.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HTTPOnly: true,
		Secure:   isSecure,
		SameSite: fiber.CookieSameSiteLaxMode,
	}
	if maxAge == 0 {
		cookie.Expires = time.Unix(0, 0).UTC()
	} else {
		cookie.Expires = time.Now().UTC().Add(time.Duration(maxAge) * time.Second)
	}
	return cookie
}

func setSessionCookies(c fiber.Ctx, payload SessionPayload, secret []byte, isSecure bool) error {
	encrypted, err := EncryptPayload(payload, secret)
	if err != nil {
		return err
	}
	chunks := splitChunks(encrypted)
	if len(chunks) > maxCookieChunks {
		return errors.New("encrypted session exceeds maximum cookie chunk limit")
	}
	if len(chunks) == 1 {
		c.Cookie(newCookie(sessionCookieName, chunks[0], sessionMaxAgeSeconds, isSecure))
		for i := 0; i < maxCookieChunks; i++ {
			c.Cookie(newCookie(sessionCookieName+"."+strconv.Itoa(i), "", 0, isSecure))
		}
		return nil
	}
	c.Cookie(newCookie(sessionCookieName, "", 0, isSecure))
	for i, chunk := range chunks {
		c.Cookie(newCookie(sessionCookieName+"."+strconv.Itoa(i), chunk, sessionMaxAgeSeconds, isSecure))
	}
	for i := len(chunks); i < maxCookieChunks; i++ {
		c.Cookie(newCookie(sessionCookieName+"."+strconv.Itoa(i), "", 0, isSecure))
	}
	return nil
}

func clearSessionCookies(c fiber.Ctx, isSecure bool) {
	c.Cookie(newCookie(sessionCookieName, "", 0, isSecure))
	for i := 0; i < maxCookieChunks; i++ {
		c.Cookie(newCookie(sessionCookieName+"."+strconv.Itoa(i), "", 0, isSecure))
	}
}

func setSingleEncryptedCookie(c fiber.Ctx, name string, payload any, secret []byte, maxAge int, isSecure bool) error {
	enc, err := EncryptPayload(payload, secret)
	if err != nil {
		return err
	}
	c.Cookie(newCookie(name, enc, maxAge, isSecure))
	return nil
}

func clearSingleCookie(c fiber.Ctx, name string, isSecure bool) {
	c.Cookie(newCookie(name, "", 0, isSecure))
}

func isSecureRequest(c fiber.Ctx, isProd bool) bool {
	if isProd {
		return true
	}
	if proto := strings.ToLower(strings.TrimSpace(strings.Split(c.Get("X-Forwarded-Proto"), ",")[0])); proto == "https" {
		return true
	}
	return strings.EqualFold(c.Protocol(), "https")
}
