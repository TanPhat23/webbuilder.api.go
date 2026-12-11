package security

import (
	"bytes"
	"encoding/base64"
	"errors"
	"testing"
)

func testBox(t *testing.T) *SecretBox {
	t.Helper()
	box, err := NewSecretBox(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestSecretBoxRoundTrip(t *testing.T) {
	box := testBox(t)
	var _ Sealer = box

	sealed, err := box.Seal([]byte("figd_secret"), []byte("user-1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("figd_secret")) {
		t.Fatal("ciphertext contains the plaintext")
	}
	plain, err := box.Open(sealed, []byte("user-1"))
	if err != nil || string(plain) != "figd_secret" {
		t.Fatalf("Open = %q, %v", plain, err)
	}
}

func TestSecretBoxRejectsTamperingAndWrongAssociatedData(t *testing.T) {
	box := testBox(t)
	sealed, _ := box.Seal([]byte("figd_secret"), []byte("user-1"))

	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 1
	if _, err := box.Open(tampered, []byte("user-1")); !errors.Is(err, ErrCiphertext) {
		t.Errorf("tampered: err = %v", err)
	}
	if _, err := box.Open(sealed, []byte("user-2")); !errors.Is(err, ErrCiphertext) {
		t.Errorf("other user: err = %v", err)
	}
	if _, err := box.Open([]byte("short"), []byte("user-1")); !errors.Is(err, ErrCiphertext) {
		t.Errorf("short: err = %v", err)
	}
}

func TestSecretBoxKeyValidation(t *testing.T) {
	if _, err := NewSecretBox(make([]byte, 16)); err == nil {
		t.Error("16-byte key accepted")
	}
	t.Setenv(EncryptionKeyEnv, "")
	if _, err := NewSecretBoxFromEnv(); err == nil {
		t.Error("missing env accepted")
	}
	t.Setenv(EncryptionKeyEnv, "not base64!!")
	if _, err := NewSecretBoxFromEnv(); err == nil {
		t.Error("bad base64 accepted")
	}
	t.Setenv(EncryptionKeyEnv, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	if _, err := NewSecretBoxFromEnv(); err != nil {
		t.Errorf("valid key rejected: %v", err)
	}
}
