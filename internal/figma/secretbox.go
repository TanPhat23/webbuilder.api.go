package figma

import "my-go-app/internal/platform/security"

// Compatibility aliases/wrappers while internal/figma remains in place until Phase 2.

const EncryptionKeyEnv = security.EncryptionKeyEnv

var ErrCiphertext = security.ErrCiphertext

type SecretBox = security.SecretBox

func NewSecretBox(key []byte) (*SecretBox, error) {
	return security.NewSecretBox(key)
}

func NewSecretBoxFromEnv() (*SecretBox, error) {
	return security.NewSecretBoxFromEnv()
}
