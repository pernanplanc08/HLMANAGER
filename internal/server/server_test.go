package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"roscale64/internal/accounts"
	"roscale64/internal/cluster"
	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/notify"
	"roscale64/internal/optimizer"
	"roscale64/internal/rambridge"
	"roscale64/internal/telemetry"
)

func newTestServer(t *testing.T) (*Server, *config.Store, *cluster.Manager, *accounts.Vault) {
	t.Helper()
	dir := t.TempDir()
	store := config.NewStore(dir)
	eng := optimizer.NewEngine(store)
	eng.SetLogDir(dir)
	holder := mutex.NewHolder()
	notifier := notify.New(store)
	tele := telemetry.NewManager(store)
	vault := accounts.NewVault(dir, store, eng, holder)
	vault.SetTelemetry(tele)
	vault.SetNotifier(notifier)
	bridge := rambridge.NewBridge(store, eng)
	clust := cluster.NewManager(store, eng, vault, notifier)
	t.Cleanup(func() {
		clust.Stop()
		tele.Stop()
		eng.Stop()
	})
	srv := New(dir, "http://127.0.0.1:17964", "handoff-secret-tok", store, eng, holder, vault, tele, bridge, clust, notifier, nil, nil)
	return srv, store, clust, vault
}

func doReq(h http.Handler, method, path, remoteAddr string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.RemoteAddr = remoteAddr
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestVaultLifecycleAndLockedGuard(t *testing.T) {
	srv, _, _, _ := newTestServer(t)
	h := srv.Handler()

	// Setup passcode
	rec := doReq(h, "POST", "/api/vault/setup", "127.0.0.1:50001", map[string]string{"passcode": "pass1234"})
	if rec.Code != 200 {
		t.Fatalf("vault setup failed: %d %s", rec.Code, rec.Body.String())
	}

	// Lock vault -> protected endpoint must return 423 Locked
	rec = doReq(h, "POST", "/api/vault/lock", "127.0.0.1:50001", nil)
	if rec.Code != 200 {
		t.Fatalf("vault lock failed: %d", rec.Code)
	}
	rec = doReq(h, "POST", "/api/accounts/remove-duplicates", "127.0.0.1:50001", map[string]any{})
	if rec.Code != http.StatusLocked {
		t.Fatalf("expected 423 Locked when vault locked, got %d", rec.Code)
	}

	// Wrong unlock -> 401
	rec = doReq(h, "POST", "/api/vault/unlock", "127.0.0.1:50001", map[string]string{"passcode": "wrongpass"})
	if rec.Code != 401 {
		t.Fatalf("expected 401 on wrong passcode, got %d", rec.Code)
	}

	// Correct unlock -> 200
	rec = doReq(h, "POST", "/api/vault/unlock", "127.0.0.1:50001", map[string]string{"passcode": "pass1234"})
	if rec.Code != 200 {
		t.Fatalf("expected 200 on unlock, got %d %s", rec.Code, rec.Body.String())
	}

	// Change passcode
	rec = doReq(h, "POST", "/api/vault/change-passcode", "127.0.0.1:50001", map[string]string{
		"oldPasscode": "pass1234",
		"newPasscode": "newpass5678",
	})
	if rec.Code != 200 {
		t.Fatalf("change-passcode failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestRemoteAccessAuthBruteForceAndStrictLocalGuardrails(t *testing.T) {
	srv, _, _, _ := newTestServer(t)
	h := srv.Handler()
	remoteIP := "100.64.0.42:54321"

	// Unlock vault locally first
	doReq(h, "POST", "/api/vault/setup", "127.0.0.1:50001", map[string]string{"passcode": "vault1234"})

	// By default RemoteAccessEnabled is false -> remote /api/status must be 403 Forbidden
	rec := doReq(h, "GET", "/api/status", remoteIP, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when remote access disabled, got %d", rec.Code)
	}

	// Enable Remote Access from localhost with separate remote password
	rec = doReq(h, "POST", "/api/auth/config", "127.0.0.1:50001", map[string]any{
		"enabled":    true,
		"password":   "remotePass#99",
		"remotePort": 17965,
	})
	if rec.Code != 200 {
		t.Fatalf("auth/config failed: %d %s", rec.Code, rec.Body.String())
	}

	// Remote unauthenticated /api/status -> 401 with remoteAuthRequired=true
	rec = doReq(h, "GET", "/api/status", remoteIP, nil)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "remoteAuthRequired") {
		t.Fatalf("expected 401 remoteAuthRequired, got %d %s", rec.Code, rec.Body.String())
	}

	// Remote brute-force lockout: 5 wrong passwords -> 5th returns 429 Too Many Requests
	for i := 1; i <= 5; i++ {
		rec = doReq(h, "POST", "/api/auth/login", "100.64.0.99:55555", map[string]string{"password": "badpassword"})
		if i < 5 && rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i, rec.Code)
		}
		if i == 5 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("attempt 5: expected 429 lockout, got %d %s", rec.Code, rec.Body.String())
		}
	}

	// Valid remote login from clean IP -> sets HttpOnly session cookie
	rec = doReq(h, "POST", "/api/auth/login", remoteIP, map[string]string{"password": "remotePass#99"})
	if rec.Code != 200 {
		t.Fatalf("valid remote login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly %s cookie, got %+v", sessionCookieName, cookies)
	}
	sessCookie := cookies[0]

	// Authenticated remote /api/status succeeds AND redacts secrets from config!
	rec = doReq(h, "GET", "/api/status", remoteIP, nil, sessCookie)
	if rec.Code != 200 {
		t.Fatalf("authenticated remote /api/status failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "remotePassHash") || strings.Contains(rec.Body.String(), "remotePassSalt") {
		t.Fatalf("remote status leaked password hash/salt!")
	}

	// Strict localhost-only endpoints MUST return 403 even with a valid remote session!
	strictEndpoints := []struct {
		method string
		path   string
	}{
		{"POST", "/api/accounts/export"},
		{"POST", "/api/vault/change-passcode"},
		{"POST", "/api/auth/config"},
		{"POST", "/api/shutdown"},
		{"POST", "/api/system/handoff"},
		{"POST", "/api/vault/migrate-portable"},
	}
	for _, ep := range strictEndpoints {
		rec = doReq(h, ep.method, ep.path, remoteIP, map[string]any{}, sessCookie)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected strict local-only 403 on %s %s from remote, got %d", ep.method, ep.path, rec.Code)
		}
	}

	// Logout invalidates session
	doReq(h, "POST", "/api/auth/logout", remoteIP, nil, sessCookie)
	rec = doReq(h, "GET", "/api/status", remoteIP, nil, sessCookie)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", rec.Code)
	}
}

func TestClusterHeartbeatHMACAndReplayProtection(t *testing.T) {
	srv, store, clust, _ := newTestServer(t)
	h := srv.Handler()
	secret := "hlm_test_hmac_secret_1234567890"
	_ = store.Update(func(c *config.Config) {
		c.ClusterMode = "hub"
		c.ClusterSecret = secret
		c.ClusterStrictHMAC = true
	})

	payload := cluster.HeartbeatPayload{
		NodeName: "VPS-SG-01",
		Version:  "2.9.0",
		Unlocked: true,
	}
	rawBody, _ := json.Marshal(payload)

	// 1) Unsigned Bearer-only request must be rejected when StrictHMAC=true
	req := httptest.NewRequest("POST", "/api/cluster/heartbeat", bytes.NewReader(rawBody))
	req.RemoteAddr = "100.64.0.77:41000"
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unsigned heartbeat under StrictHMAC, got %d", rec.Code)
	}

	// 2) Valid HMAC-SHA256 signed heartbeat succeeds
	ts := time.Now().Unix()
	nonce := cluster.GenerateNonce()
	sig := cluster.SignRequest(secret, ts, nonce, rawBody)

	sendSigned := func(useTS int64, useNonce, useSig string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/cluster/heartbeat", bytes.NewReader(rawBody))
		r.RemoteAddr = "100.64.0.77:41000"
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set(cluster.HeaderTimestamp, strconv.FormatInt(useTS, 10))
		r.Header.Set(cluster.HeaderNonce, useNonce)
		r.Header.Set(cluster.HeaderSignature, useSig)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	rec = sendSigned(ts, nonce, sig)
	if rec.Code != 200 {
		t.Fatalf("valid HMAC heartbeat failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3) Replaying the exact same nonce MUST be rejected (anti-replay!)
	rec = sendSigned(ts, nonce, sig)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed nonce, got %d %s", rec.Code, rec.Body.String())
	}

	// 4) Expired timestamp MUST be rejected
	oldTS := time.Now().Add(-5 * time.Minute).Unix()
	oldNonce := cluster.GenerateNonce()
	rec = sendSigned(oldTS, oldNonce, cluster.SignRequest(secret, oldTS, oldNonce, rawBody))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on expired timestamp, got %d", rec.Code)
	}

	// 5) Queue a RemoteCommand -> next signed heartbeat returns a SIGNED command!
	if err := clust.QueueCommand("VPS-SG-01", cluster.RemoteCommand{Action: "trim_ram"}); err != nil {
		t.Fatalf("QueueCommand failed: %v", err)
	}
	nonce2 := cluster.GenerateNonce()
	rec = sendSigned(time.Now().Unix(), nonce2, cluster.SignRequest(secret, time.Now().Unix(), nonce2, rawBody))
	if rec.Code != 200 {
		t.Fatalf("second signed heartbeat failed: %d", rec.Code)
	}
	var hResp cluster.HeartbeatResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &hResp); err != nil || len(hResp.Commands) != 1 {
		t.Fatalf("expected 1 signed command, got %+v", hResp)
	}
	if hResp.Commands[0].Signature == "" || hResp.Commands[0].Nonce == "" {
		t.Fatalf("expected RemoteCommand to be HMAC-signed, got %+v", hResp.Commands[0])
	}
	if err := cluster.VerifyCommand(secret, hResp.Commands[0], cluster.NewReplayCache(), time.Now()); err != nil {
		t.Fatalf("returned RemoteCommand signature invalid: %v", err)
	}
}

func TestSystemEndpointsAndConfigPreservation(t *testing.T) {
	srv, store, _, _ := newTestServer(t)
	h := srv.Handler()

	// Ping
	rec := doReq(h, "GET", "/api/system/ping", "127.0.0.1:50001", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "HLMANAGER") {
		t.Fatalf("ping failed: %d %s", rec.Code, rec.Body.String())
	}

	// Diagnostics
	rec = doReq(h, "GET", "/api/system/diagnostics", "127.0.0.1:50001", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "robloxMutexName") {
		t.Fatalf("diagnostics failed: %d %s", rec.Code, rec.Body.String())
	}

	// Handoff with bad token -> 403
	rec = doReq(h, "POST", "/api/system/handoff", "127.0.0.1:50001", map[string]string{"token": "wrong", "newVersion": "3.0.0"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on bad handoff token, got %d", rec.Code)
	}

	// Config POST preserves remote password hash & cluster secret
	hash, salt, _ := HashRemotePassword("secret999")
	_ = store.Update(func(c *config.Config) {
		c.RemoteAccessEnabled = true
		c.RemotePassHash = hash
		c.RemotePassSalt = salt
		c.ClusterSecret = "hlm_keep_secret_12345"
	})
	rec = doReq(h, "POST", "/api/config", "127.0.0.1:50001", map[string]any{
		"fpsCap": 20,
	})
	if rec.Code != 200 {
		t.Fatalf("POST /api/config failed: %d %s", rec.Code, rec.Body.String())
	}
	after := store.Get()
	if after.RemotePassHash != hash || after.ClusterSecret != "hlm_keep_secret_12345" || !after.RemoteAccessEnabled {
		t.Fatalf("POST /api/config clobbered preserved auth/cluster secrets: %+v", after)
	}
	if fmt.Sprint(after.FpsCap) != "20" {
		t.Fatalf("expected FpsCap=20, got %d", after.FpsCap)
	}
}

func TestAccountsGroupsOptimizerClusterNotifyRoutes(t *testing.T) {
	srv, _, _, _ := newTestServer(t)
	h := srv.Handler()
	local := "127.0.0.1:50001"

	// Setup vault
	if rec := doReq(h, "POST", "/api/vault/setup", local, map[string]string{"passcode": "pass1234"}); rec.Code != 200 {
		t.Fatalf("setup failed: %d", rec.Code)
	}

	// Vault settings & backup snapshots
	for _, ep := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/vault/status", nil},
		{"POST", "/api/vault/autolock", map[string]any{"minutes": 15}},
		{"POST", "/api/vault/autorejoin", map[string]any{"enabled": true}},
		{"GET", "/api/vault/backups", nil},
		{"POST", "/api/vault/backups/create", map[string]any{"reason": "unit"}},
		{"GET", "/api/vault/backup", nil},
	} {
		if rec := doReq(h, ep.method, ep.path, local, ep.body); rec.Code != 200 {
			t.Fatalf("%s %s failed: %d %s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}

	// Groups CRUD + Account import, bulk-search, note, assign-group, export, remove-duplicates
	recGrp := doReq(h, "POST", "/api/groups/save", local, map[string]any{"name": "FarmA", "color": "#38bdf8", "defaultPlaceId": "2753915549"})
	if recGrp.Code != 200 {
		t.Fatalf("groups/save failed: %d %s", recGrp.Code, recGrp.Body.String())
	}
	var grpResp struct {
		Group struct {
			ID string `json:"id"`
		} `json:"group"`
	}
	_ = json.Unmarshal(recGrp.Body.Bytes(), &grpResp)
	impBody := map[string]any{
		"cookies": "alpha_user:pw:_|WARNING:-DO-NOT-SHARE-THIS.--COOKIE_ALPHA_123456789012345678901234567890\nbeta_user:pw:_|WARNING:-DO-NOT-SHARE-THIS.--COOKIE_BETA_123456789012345678901234567890",
		"group":   "FarmA",
		"note":    "batch1",
		"verify":  false,
	}
	if rec := doReq(h, "POST", "/api/accounts/import", local, impBody); rec.Code != 200 {
		t.Fatalf("import failed: %d %s", rec.Code, rec.Body.String())
	}
	recBS := doReq(h, "POST", "/api/accounts/bulk-search", local, map[string]any{"usernames": "alpha_user\nmissing_user", "mode": "exact"})
	if recBS.Code != 200 || !strings.Contains(recBS.Body.String(), "alpha_user") {
		t.Fatalf("bulk-search failed: %d %s", recBS.Code, recBS.Body.String())
	}
	var bsResp struct {
		Result struct {
			MatchedIDs []string `json:"matchedIds"`
		} `json:"result"`
	}
	_ = json.Unmarshal(recBS.Body.Bytes(), &bsResp)
	if len(bsResp.Result.MatchedIDs) == 0 {
		t.Fatalf("expected matchedIds from bulk-search")
	}
	accID := bsResp.Result.MatchedIDs[0]
	if rec := doReq(h, "POST", "/api/accounts/note", local, map[string]any{"id": accID, "note": "updated-note"}); rec.Code != 200 {
		t.Fatalf("accounts/note failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(h, "POST", "/api/accounts/note-bulk", local, map[string]any{"ids": []string{accID}, "note": "bulk-note"}); rec.Code != 200 {
		t.Fatalf("accounts/note-bulk failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(h, "POST", "/api/accounts/assign-group", local, map[string]any{"ids": []string{accID}, "group": "FarmA"}); rec.Code != 200 {
		t.Fatalf("accounts/assign-group failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(h, "POST", "/api/accounts/export", local, map[string]any{"ids": []string{accID}, "passcode": "pass1234"}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "COOKIE_ALPHA") {
		t.Fatalf("local accounts/export failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(h, "POST", "/api/accounts/remove-duplicates", local, map[string]any{}); rec.Code != 200 {
		t.Fatalf("remove-duplicates failed: %d", rec.Code)
	}
	if rec := doReq(h, "POST", "/api/accounts/remove-dead", local, map[string]any{}); rec.Code != 200 {
		t.Fatalf("remove-dead failed: %d", rec.Code)
	}
	if rec := doReq(h, "POST", "/api/accounts/remove", local, map[string]any{"ids": []string{accID}}); rec.Code != 200 {
		t.Fatalf("accounts/remove failed: %d", rec.Code)
	}
	if rec := doReq(h, "POST", "/api/groups/delete", local, map[string]any{"id": grpResp.Group.ID}); rec.Code != 200 {
		t.Fatalf("groups/delete failed: %d %s", rec.Code, rec.Body.String())
	}

	// Telemetry ingest & reset
	fps := 30.0
	if rec := doReq(h, "POST", "/api/telemetry", local, map[string]any{"username": "alpha_user", "fps": fps, "quest": "Farm"}); rec.Code != 200 {
		t.Fatalf("telemetry ingest failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(h, "POST", "/api/telemetry/reset", local, map[string]any{}); rec.Code != 200 {
		t.Fatalf("telemetry reset failed: %d", rec.Code)
	}

	// Optimizer, Window, Mutex, Notify, Cluster config routes
	strictTrue := true
	tlsTrue := true
	for _, ep := range []struct {
		method, path string
		body         any
		wantCode     int
	}{
		{"POST", "/api/optimizer/preset", map[string]any{"name": "low_end"}, 200},
		{"POST", "/api/optimizer/apply", map[string]any{}, 200},
		{"POST", "/api/optimizer/restore", map[string]any{}, 200},
		{"POST", "/api/optimizer/trim-ram", map[string]any{}, 200},
		{"POST", "/api/optimizer/wasapi-mute", map[string]any{"mute": true}, 200},
		{"POST", "/api/windows/arrange", map[string]any{"mode": "mini"}, 400},
		{"POST", "/api/windows/ghost", map[string]any{"enabled": false}, 200},
		{"POST", "/api/mutex/disable", map[string]any{}, 200},
		{"GET", "/api/ram/status", nil, 200},
		{"POST", "/api/ram/wave-cancel", map[string]any{}, 200},
		{"POST", "/api/accounts/launch-cancel", map[string]any{}, 200},
		{"POST", "/api/cluster/config", map[string]any{
			"mode":   "worker",
			"hubUrl": "hlm_deadbeef1234567890",
		}, 400},
		{"POST", "/api/cluster/config", map[string]any{
			"mode":           "worker",
			"hubUrl":         "https://hlmanager-cloud-hub.run.app",
			"fallbackHubUrl": "not-a-url",
		}, 400},
		{"POST", "/api/cluster/config", map[string]any{
			"mode":           "hub",
			"nodeName":       "Master-1",
			"bindAddr":       "0.0.0.0",
			"remotePort":     17965,
			"tlsEnabled":     &tlsTrue,
			"strictHmac":     &strictTrue,
			"fallbackHubUrl": "https://100.64.0.2:17965",
			"generateSecret": true,
		}, 200},
		{"POST", "/api/config", map[string]any{
			"executorCompanionMode": true,
			"holdMutexOnStartup":    true,
			"autoRejoinEnabled":     true,
		}, 200},
		{"POST", "/api/cluster/remove-node", map[string]any{"nodeName": "nonexistent"}, 200},
		{"POST", "/api/notify/config", map[string]any{
			"notifyOnDeadCookie":  true,
			"notifyOnDisconnect":  true,
			"notifyOnNodeOffline": true,
			"notifyOnHighRam":     true,
		}, 200},
		{"GET", "/api/status", nil, 200},
		{"GET", "/api/auth/status", nil, 200},
		{"POST", "/api/auth/logout-all", map[string]any{}, 200},
	} {
		if rec := doReq(h, ep.method, ep.path, local, ep.body); rec.Code != ep.wantCode {
			t.Fatalf("%s %s got %d, want %d: %s", ep.method, ep.path, rec.Code, ep.wantCode, rec.Body.String())
		}
	}

	if gotCfg := srv.store.Get(); !gotCfg.ExecutorCompanionMode || gotCfg.HoldMutexOnStartup || gotCfg.AutoRejoinEnabled {
		t.Fatalf("expected ExecutorCompanionMode to force HoldMutexOnStartup=false and AutoRejoinEnabled=false, got %+v", gotCfg)
	}
}
