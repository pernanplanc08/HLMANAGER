package vaultcrypto

import (
	"bytes"
	"encoding/base64"
	"path/filepath"
	"testing"
)

func TestEncryptDecryptTamperAndZeroing(t *testing.T) {
	sess, err := NewSession("MySecretPin2026")
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	secret := []byte(`[{"username":"hardlinegame14837","cookie":"_|WARNING:-TEST-SECRET-COOKIE"}]`)

	env, err := sess.Seal(secret)
	if err != nil {
		t.Fatalf("Seal failed: %v", err)
	}

	// Write & read atomically
	p := filepath.Join(t.TempDir(), "vault.enc.json")
	if err := WriteEnvelopeAtomic(p, env); err != nil {
		t.Fatalf("WriteEnvelopeAtomic failed: %v", err)
	}
	loaded, err := ReadEnvelope(p)
	if err != nil {
		t.Fatalf("ReadEnvelope failed: %v", err)
	}

	// Wrong passcode must fail
	badSess, err := DeriveFromEnvelope("WrongPasscode", loaded)
	if err != nil {
		t.Fatalf("DeriveFromEnvelope failed: %v", err)
	}
	if _, err := badSess.Open(loaded); err == nil {
		t.Fatalf("expected error on wrong passcode")
	}

	// Correct passcode must succeed
	goodSess, err := DeriveFromEnvelope("MySecretPin2026", loaded)
	if err != nil {
		t.Fatalf("DeriveFromEnvelope good failed: %v", err)
	}
	plain, err := goodSess.Open(loaded)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if !bytes.Equal(plain, secret) {
		t.Fatalf("decrypted mismatch: got %q", string(plain))
	}

	// Tampered ciphertext must fail GCM authentication
	rawCT, _ := base64.StdEncoding.DecodeString(loaded.CiphertextB64)
	rawCT[0] ^= 0xFF
	loaded.CiphertextB64 = base64.StdEncoding.EncodeToString(rawCT)
	if _, err := goodSess.Open(loaded); err == nil {
		t.Fatalf("expected error on tampered ciphertext")
	}

	// Key zeroing
	keyRef := goodSess.Key
	goodSess.Wipe()
	for i, b := range keyRef {
		if b != 0 {
			t.Fatalf("expected zeroed key byte at %d, got %d", i, b)
		}
	}
}
