package cluster

import (
	"testing"
	"time"
)

func TestCookieRelayEncryptionAndCommandSigning(t *testing.T) {
	secret := "hlm_0123456789abcdef0123456789abcdef0123456789abcdef"
	sample := "_|WARNING:-DO-NOT-SHARE-THIS.--TEST-COOKIE-1\n_|WARNING:-DO-NOT-SHARE-THIS.--TEST-COOKIE-2"

	enc, err := EncryptSecretPayload(secret, sample)
	if err != nil {
		t.Fatalf("EncryptSecretPayload failed: %v", err)
	}
	if enc == "" || enc == sample {
		t.Fatalf("expected non-empty ciphertext")
	}

	got, err := DecryptSecretPayload(secret, enc)
	if err != nil {
		t.Fatalf("DecryptSecretPayload failed: %v", err)
	}
	if got != sample {
		t.Fatalf("roundtrip mismatch: got %q want %q", got, sample)
	}

	// Wrong secret must fail GCM authentication
	if _, err := DecryptSecretPayload("hlm_wrong_secret", enc); err == nil {
		t.Fatalf("expected error with wrong cluster secret")
	}

	// HMAC signing & tamper detection for import_cookies
	cmd := RemoteCommand{
		ID:               "cmd123",
		Action:           "import_cookies",
		Group:            "Farm-A",
		Note:             "Batch 1",
		EncryptedCookies: enc,
		Verify:           true,
	}
	SignCommand(secret, &cmd)
	cache := NewReplayCache()
	if err := VerifyCommand(secret, cmd, cache, time.Now()); err != nil {
		t.Fatalf("VerifyCommand failed on valid import_cookies: %v", err)
	}

	// Tampering Verify flag must fail HMAC check
	tampered := cmd
	tampered.Verify = false
	tampered.Nonce = GenerateNonce() // avoid replay error, test sig failure
	if err := VerifyCommand(secret, tampered, NewReplayCache(), time.Now()); err == nil {
		t.Fatalf("expected HMAC failure when Verify flag tampered")
	}
}
