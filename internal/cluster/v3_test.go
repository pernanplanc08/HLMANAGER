package cluster

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"roscale64/internal/accounts"
	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/notify"
	"roscale64/internal/optimizer"
)

func TestRemoteCommandGroupAndNoteHMACVerification(t *testing.T) {
	secret := "hlm_test_v3_secret_key_123456"
	cmd := RemoteCommand{
		ID:         "cmd-v3-1",
		Action:     "set_group",
		AccountIDs: []string{"acc1", "acc2"},
		Group:      "Farm-VIP",
		Note:       "Auto farm",
	}
	SignCommand(secret, &cmd)
	cache := NewReplayCache()
	if err := VerifyCommand(secret, cmd, cache, time.Now()); err != nil {
		t.Fatalf("expected valid signed set_group command, got: %v", err)
	}

	// Tampering with Group MUST fail HMAC verification
	tampered := cmd
	tampered.Group = "Hacked"
	tampered.Nonce = GenerateNonce()
	if err := VerifyCommand(secret, tampered, NewReplayCache(), time.Now()); err == nil {
		t.Fatalf("expected tampered Group to fail HMAC verification")
	}

	// Backward compatibility: empty Group & Note MUST produce the exact v2.9 canonical format (10 fields)
	legacyCmd := RemoteCommand{
		ID:       "cmd-legacy",
		Action:   "trim_ram",
		IssuedAt: 1700000000,
		Nonce:    "0123456789abcdef0123456789abcdef",
	}
	got := commandCanonicalPayload(legacyCmd)
	want := "cmd-legacy|trim_ram|1700000000|0123456789abcdef0123456789abcdef|||||0|"
	if got != want {
		t.Fatalf("v2.9 canonical format mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestPushEncryptedVaultToHub(t *testing.T) {
	dir := t.TempDir()
	store := config.NewStore(dir)
	eng := optimizer.NewEngine(store)
	v := accounts.NewVault(dir, store, eng, mutex.NewHolder())
	if _, err := v.SetupPasscode("PassV3Test99"); err != nil {
		t.Fatalf("SetupPasscode failed: %v", err)
	}

	secret := "hlm_relay_secret_0123456789abcdef"
	var gotTarget, gotCipher string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cluster/relay-vault" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if err := VerifyRequest(
			secret,
			r.Header.Get(HeaderTimestamp),
			r.Header.Get(HeaderNonce),
			r.Header.Get(HeaderSignature),
			raw,
			NewReplayCache(),
			time.Now(),
		); err != nil {
			w.WriteHeader(401)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		var body struct {
			SourceNodeName     string `json:"sourceNodeName"`
			TargetNodeName     string `json:"targetNodeName"`
			EncryptedVaultJSON string `json:"encryptedVaultJson"`
		}
		_ = json.Unmarshal(raw, &body)
		gotTarget = body.TargetNodeName
		gotCipher = body.EncryptedVaultJSON
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer ts.Close()

	_ = store.Update(func(c *config.Config) {
		c.ClusterMode = "worker"
		c.ClusterNodeName = "PC-Utama"
		c.ClusterHubURL = ts.URL
		c.ClusterSecret = secret
	})

	mgr := NewManager(store, eng, v, notify.New(store))
	if err := mgr.PushEncryptedVaultToHub("VPS-SG-01"); err != nil {
		t.Fatalf("PushEncryptedVaultToHub failed: %v", err)
	}
	if gotTarget != "VPS-SG-01" || gotCipher == "" {
		t.Fatalf("expected relayed target VPS-SG-01 & non-empty ciphertext, got target=%q len=%d", gotTarget, len(gotCipher))
	}
}
