package cluster

import (
	"crypto/tls"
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

func TestHubWorkerZeroCookieSyncAndRemoteCommand(t *testing.T) {
	secret := GenerateSecret()

	// Setup Master Hub
	hubDir := t.TempDir()
	hubStore := config.NewStore(hubDir)
	_ = hubStore.Update(func(c *config.Config) {
		c.ClusterMode = "hub"
		c.ClusterNodeName = "PC-Master"
		c.ClusterSecret = secret
	})
	hubEng := optimizer.NewEngine(hubStore)
	hubVault := accounts.NewVault(hubDir, hubStore, hubEng, mutex.NewHolder())
	hubMgr := NewManager(hubStore, hubEng, hubVault, notify.New(hubStore))

	// Expose Hub heartbeat endpoint on httptest server with HMAC-SHA256 validation
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		legacy, err := hubMgr.ValidateHeartbeatRequest(
			r.Header.Get("Authorization"),
			r.Header.Get(HeaderTimestamp),
			r.Header.Get(HeaderNonce),
			r.Header.Get(HeaderSignature),
			raw,
		)
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(HeartbeatResponse{OK: false, Error: err.Error()})
			return
		}
		var payload HeartbeatPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			w.WriteHeader(400)
			return
		}
		res := hubMgr.HandleHeartbeatWithMeta(payload, r.RemoteAddr, legacy)
		_ = json.NewEncoder(w).Encode(res)
	}))
	defer hubSrv.Close()

	// Setup Worker VPS
	wkDir := t.TempDir()
	wkStore := config.NewStore(wkDir)
	_ = wkStore.Update(func(c *config.Config) {
		c.ClusterMode = "worker"
		c.ClusterNodeName = "VPS-SG-01"
		c.ClusterHubURL = hubSrv.URL
		c.ClusterSecret = secret
	})
	wkEng := optimizer.NewEngine(wkStore)
	wkVault := accounts.NewVault(wkDir, wkStore, wkEng, mutex.NewHolder())
	if _, err := wkVault.SetupPasscode("PinVPS99"); err != nil {
		t.Fatal(err)
	}
	wkVault.ImportCookies("vps_user_1:pw:_|WARNING:-DO-NOT-SHARE-THIS.--SECRET_COOKIE_DO_NOT_LEAK_01234567890123456789", "Farm SG", "SG-Team", false)
	wkMgr := NewManager(wkStore, wkEng, wkVault, notify.New(wkStore))

	// 1) Worker pushes HMAC-signed heartbeat to Hub
	if err := wkMgr.TestWorkerConnection(); err != nil {
		t.Fatalf("worker heartbeat failed: %v", err)
	}

	snap := hubMgr.Snapshot()
	if snap.OnlineNodeCount != 1 || len(snap.Nodes) != 1 || snap.Nodes[0].NodeName != "VPS-SG-01" || snap.Nodes[0].LegacyAuth {
		t.Fatalf("unexpected hub snapshot: %+v", snap)
	}
	if len(snap.Nodes[0].Accounts) != 1 || snap.Nodes[0].Accounts[0].Username != "vps_user_1" {
		t.Fatalf("expected vps_user_1 synced to hub, got %+v", snap.Nodes[0].Accounts)
	}

	// Verify Zero-Cookie invariant: JSON of NodeStatus contains NO cookie string!
	rawSnap, _ := json.Marshal(snap)
	if contains := string(rawSnap); len(contains) > 0 && (containsSecret(contains, "SECRET_COOKIE_DO_NOT_LEAK") || containsSecret(contains, "WARNING:-DO-NOT-SHARE")) {
		t.Fatalf("SECURITY VIOLATION: cookie leaked in cluster heartbeat snapshot!")
	}

	// 2) Master Hub queues a signed remote command (autorejoin_on) -> Worker verifies & executes it!
	if err := hubMgr.QueueCommand("VPS-SG-01", RemoteCommand{Action: "autorejoin_on"}); err != nil {
		t.Fatalf("QueueCommand failed: %v", err)
	}
	if err := wkMgr.TestWorkerConnection(); err != nil {
		t.Fatalf("second worker heartbeat failed: %v", err)
	}
	if !wkStore.Get().AutoRejoinEnabled {
		t.Fatalf("expected worker to execute signed remote command autorejoin_on")
	}
	snap2 := hubMgr.Snapshot()
	if len(snap2.Nodes[0].RecentLogs) == 0 {
		t.Fatalf("expected worker RecentLogs to sync to Master Hub")
	}

	// 3) E2E Encrypted Vault Sync (Master -> Worker): pushes ciphertext only, Worker replaces vault & locks
	if _, err := hubVault.SetupPasscode("MasterPin28!"); err != nil {
		t.Fatal(err)
	}
	hubVault.ImportCookies("master_synced_acc:pw:_|WARNING:-DO-NOT-SHARE-THIS.--MASTER_COOKIE_012345678901234567890123456", "Synced", "MasterGrp", false)
	if err := hubMgr.QueueVaultSync("VPS-SG-01"); err != nil {
		t.Fatalf("QueueVaultSync failed: %v", err)
	}
	if err := wkMgr.TestWorkerConnection(); err != nil {
		t.Fatalf("third worker heartbeat failed: %v", err)
	}
	if wkVault.IsUnlocked() {
		t.Fatalf("expected worker vault to lock automatically after E2E sync_vault")
	}
	if err := wkVault.Unlock("MasterPin28!"); err != nil {
		t.Fatalf("worker unlock with master passcode after E2E sync failed: %v", err)
	}
	wkViews, _ := wkVault.ListWithLiveState()
	if len(wkViews) != 1 || wkViews[0].Username != "master_synced_acc" {
		t.Fatalf("expected master_synced_acc on worker after E2E vault sync, got %+v", wkViews)
	}
}

func TestTLSCertPinningAndCommandTamperReplay(t *testing.T) {
	certDir := t.TempDir()
	_, _, fp, pair, err := EnsureSelfSignedCert(certDir)
	if err != nil || len(fp) != 64 {
		t.Fatalf("EnsureSelfSignedCert failed: fp=%q err=%v", fp, err)
	}
	// Reloading from same dir must preserve fingerprint!
	_, _, fp2, _, err := EnsureSelfSignedCert(certDir)
	if err != nil || fp2 != fp {
		t.Fatalf("expected stable cert fingerprint across reloads: %q vs %q (%v)", fp, fp2, err)
	}

	// Start TLS test server using our generated cert
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	ts.StartTLS()
	defer ts.Close()

	// Matching pin succeeds
	cliGood := NewWorkerHTTPClient(fp, 3*time.Second)
	resp, err := cliGood.Get(ts.URL)
	if err != nil {
		t.Fatalf("expected pinned TLS client to succeed: %v", err)
	}
	resp.Body.Close()

	// Wrong pin MUST fail (MITM protection!)
	cliBad := NewWorkerHTTPClient("0000000000000000000000000000000000000000000000000000000000000000", 3*time.Second)
	if _, err := cliBad.Get(ts.URL); err == nil {
		t.Fatalf("expected mismatched TLS pin to be rejected!")
	}

	// Command signature tamper & replay checks
	secret := "hlm_cmd_secret_test"
	cmd := RemoteCommand{ID: "cmd1", Action: "close_all"}
	SignCommand(secret, &cmd)
	cache := NewReplayCache()
	now := time.Now()
	if err := VerifyCommand(secret, cmd, cache, now); err != nil {
		t.Fatalf("valid signed command rejected: %v", err)
	}
	// Replay same command must fail
	if err := VerifyCommand(secret, cmd, cache, now); err == nil {
		t.Fatalf("replayed command was not rejected!")
	}
	// Tampering with Action must fail
	tampered := cmd
	tampered.Nonce = GenerateNonce()
	tampered.Action = "trim_ram"
	if err := VerifyCommand(secret, tampered, NewReplayCache(), now); err == nil {
		t.Fatalf("tampered command was not rejected!")
	}
}

func TestWorkerAutomaticFailoverToBackupHub(t *testing.T) {
	secret := GenerateSecret()

	// Start only the Backup Hub; Primary Hub URL points to a closed port
	backupDir := t.TempDir()
	bStore := config.NewStore(backupDir)
	_ = bStore.Update(func(c *config.Config) {
		c.ClusterMode = "hub"
		c.ClusterNodeName = "Backup-Hub"
		c.ClusterSecret = secret
	})
	bEng := optimizer.NewEngine(bStore)
	bVault := accounts.NewVault(backupDir, bStore, bEng, mutex.NewHolder())
	bMgr := NewManager(bStore, bEng, bVault, notify.New(bStore))
	backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		legacy, err := bMgr.ValidateHeartbeatRequest(r.Header.Get("Authorization"), r.Header.Get(HeaderTimestamp), r.Header.Get(HeaderNonce), r.Header.Get(HeaderSignature), raw)
		if err != nil {
			w.WriteHeader(401)
			return
		}
		var payload HeartbeatPayload
		_ = json.Unmarshal(raw, &payload)
		_ = json.NewEncoder(w).Encode(bMgr.HandleHeartbeatWithMeta(payload, r.RemoteAddr, legacy))
	}))
	defer backupSrv.Close()

	// Dead primary server
	deadPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadPrimary.URL
	deadPrimary.Close()

	wkDir := t.TempDir()
	wkStore := config.NewStore(wkDir)
	_ = wkStore.Update(func(c *config.Config) {
		c.ClusterMode = "worker"
		c.ClusterNodeName = "VPS-Failover"
		c.ClusterHubURL = deadURL
		c.ClusterFallbackHubURL = backupSrv.URL
		c.ClusterSecret = secret
	})
	wkEng := optimizer.NewEngine(wkStore)
	wkVault := accounts.NewVault(wkDir, wkStore, wkEng, mutex.NewHolder())
	wkMgr := NewManager(wkStore, wkEng, wkVault, notify.New(wkStore))

	// First 2 failures stay on primary; 3rd failure triggers automatic failover to Backup Hub!
	_ = wkMgr.TestWorkerConnection()
	_ = wkMgr.TestWorkerConnection()
	if err := wkMgr.TestWorkerConnection(); err != nil {
		t.Fatalf("expected 3rd attempt to fail over to Backup Hub, got err: %v", err)
	}
	wkSnap := wkMgr.Snapshot()
	if !wkSnap.WorkerConnected || !wkSnap.UsingFallbackHub || wkSnap.ActiveHubURL != backupSrv.URL {
		t.Fatalf("expected worker connected via fallback hub, got %+v", wkSnap)
	}
	if bMgr.Snapshot().OnlineNodeCount != 1 {
		t.Fatalf("expected Backup Hub to have 1 online node")
	}
}

func containsSecret(haystack, needle string) bool {
	return len(needle) > 0 && len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
