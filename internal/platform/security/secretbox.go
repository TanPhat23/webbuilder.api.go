package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

// EncryptionKeyEnv names the base64-encoded 32-byte AES-256 key used to seal integration secrets.
const EncryptionKeyEnv = "INTEGRATION_ENCRYPTION_KEY"

// ErrCiphertext is returned when sealed data cannot be authenticated or decrypted.
var ErrCiphertext = errors.New("secretbox: ciphertext is invalid")

// Sealer encrypts and authenticates per-tenant integration secrets bound to associated data.
type Sealer interface {
	Seal(plain, associated []byte) ([]byte, error)
	Open(sealed, associated []byte) ([]byte, error)
}

// SecretBox seals integration secrets with AES-256-GCM. The output is
// nonce || ciphertext. The associated data binds a ciphertext to its owner,
// so a sealed secret copied to another tenant or provider won't open.
type SecretBox struct{ aead cipher.AEAD }

// NewSecretBox constructs a SecretBox from a raw 32-byte AES-256 key.
func NewSecretBox(key []byte) (*SecretBox, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secretbox: key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretBox{aead: aead}, nil
}

// NewSecretBoxFromEnv loads the base64-encoded 32-byte key from INTEGRATION_ENCRYPTION_KEY.
func NewSecretBoxFromEnv() (*SecretBox, error) {
	raw := strings.TrimSpace(os.Getenv(EncryptionKeyEnv))
	if raw == "" {
		return nil, fmt.Errorf("%s is not set", EncryptionKeyEnv)
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not valid base64: %w", EncryptionKeyEnv, err)
	}
	return NewSecretBox(key)
}

// Seal encrypts plain with AES-256-GCM and binds it to associated data.
func (b *SecretBox) Seal(plain, associated []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, plain, associated), nil
}

// Open verifies and decrypts sealed using the expected associated data.
func (b *SecretBox) Open(sealed, associated []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n+b.aead.Overhead() {
		return nil, ErrCiphertext
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], associated)
	if err != nil {
		return nil, ErrCiphertext
	}
	return plain, nil
}
