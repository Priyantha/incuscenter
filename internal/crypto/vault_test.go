package crypto

import (
	"bytes"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("Sup3rS3cret!")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !VerifyPassword("Sup3rS3cret!", hash) {
		t.Fatal("VerifyPassword should succeed for matching password")
	}
	if VerifyPassword("WrongPassword", hash) {
		t.Fatal("VerifyPassword should fail for wrong password")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("HashPassword should reject passwords shorter than 8 characters")
	}
}

func TestVaultEncryptDecrypt(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	v, err := NewVault(key)
	if err != nil {
		t.Fatalf("NewVault failed: %v", err)
	}
	secret := []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nTEST\n-----END OPENSSH PRIVATE KEY-----")
	enc, err := v.Encrypt(secret)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if enc == string(secret) {
		t.Fatal("encrypted output must not equal plaintext")
	}
	dec, err := v.Decrypt(enc)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if !bytes.Equal(dec, secret) {
		t.Fatalf("decrypted mismatch: got %q, want %q", dec, secret)
	}
}
