package vaultcrypto

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteEnvelopeAtomicAndShadowBakRecovery(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "vault.enc.json")

	sess, err := NewSession("PassRahasia123")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Wipe()

	orig := []byte(`{"accounts":[{"id":"1","username":"farm_tester"}]}`)
	env, err := sess.Seal(orig)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteEnvelopeAtomic(p, env); err != nil {
		t.Fatalf("WriteEnvelopeAtomic failed: %v", err)
	}
	if !HasValidEnvelope(p) {
		t.Fatalf("expected HasValidEnvelope(p) == true")
	}

	// Simulate abrupt crash truncating primary vault.enc.json to 0 bytes
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !HasValidEnvelope(p) {
		t.Fatalf("expected HasValidEnvelope to remain true via shadow .bak")
	}
	recoveredEnv, err := ReadEnvelope(p)
	if err != nil {
		t.Fatalf("expected ReadEnvelope to recover from .bak, got: %v", err)
	}
	plain, err := sess.Open(recoveredEnv)
	if err != nil || string(plain) != string(orig) {
		t.Fatalf("recovered payload mismatch: err=%v got=%q", err, string(plain))
	}

	// Simulate deleted primary file completely
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if !HasValidEnvelope(p) {
		t.Fatalf("expected HasValidEnvelope true when only .bak exists")
	}
	recovered2, err := ReadEnvelope(p)
	if err != nil {
		t.Fatalf("expected ReadEnvelope recovery after delete, got: %v", err)
	}
	plain2, err := sess.Open(recovered2)
	if err != nil || string(plain2) != string(orig) {
		t.Fatalf("second recovery mismatch: err=%v got=%q", err, string(plain2))
	}
}
