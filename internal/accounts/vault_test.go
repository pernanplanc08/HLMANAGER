package accounts

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/optimizer"
	"roscale64/internal/winapi"
)

func TestNormalizeCookie(t *testing.T) {
	sample := "_|WARNING:-DO-NOT-SHARE-THIS.--Sharing-this-will-allow-someone-to-log-in-as-you-and-to-steal-your-ROBUX-and-items.|_ABCDEF1234567890"
	c, u := NormalizeCookie("myuser:mypass:" + sample)
	if c != sample || u != "myuser" {
		t.Fatalf("got cookie=%q user=%q", c, u)
	}
	c2, _ := NormalizeCookie(".ROBLOSECURITY=" + sample + "; path=/")
	if c2 != sample {
		t.Fatalf("got cookie2=%q", c2)
	}
}

func TestVaultEncryptionMigrationGroupsAndBulkSearch(t *testing.T) {
	tmp := t.TempDir()
	store := config.NewStore(tmp)
	engine := optimizer.NewEngine(store)
	holder := mutex.NewHolder()

	// Seed a legacy v2.4 accounts-vault.json to verify seamless migration!
	legacyTok := "_|WARNING:-DO-NOT-SHARE-THIS.--LEGACY_TOKEN_012345678901234567890123456789"
	dpapiEnc, _ := winapi.DPAPIEncrypt([]byte(legacyTok))
	legacyRecs := []AccountRecord{
		{ID: "leg1", Username: "legacy_farm_01", Group: "OldTeam", CookieEnc: dpapiEnc, CookieHash: hashCookie(legacyTok), BaseStatus: "active"},
	}
	lb, _ := json.Marshal(legacyRecs)
	_ = os.WriteFile(filepath.Join(tmp, "accounts-vault.json"), lb, 0o600)

	vault := NewVault(tmp, store, engine, holder)
	st := vault.SecurityStatus()
	if !st.NeedsSetup || !st.NeedsMigration || st.LegacyCount != 1 || st.Unlocked {
		t.Fatalf("unexpected initial security status: %+v", st)
	}

	// Setup passcode -> migrates legacy account into vault.enc.json and wipes legacy file
	migrated, err := vault.SetupPasscode("PinRahasia99")
	if err != nil || migrated != 1 {
		t.Fatalf("SetupPasscode failed: migrated=%d err=%v", migrated, err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "accounts-vault.json")); !os.IsNotExist(err) {
		t.Fatalf("expected legacy accounts-vault.json to be securely deleted")
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth":
			if strings.Contains(r.Header.Get("Cookie"), "VALIDTOKEN") {
				w.WriteHeader(200)
				_, _ = w.Write([]byte(`{"id":999111,"name":"hardlinegame14837","displayName":"Hardline"}`))
			} else {
				w.WriteHeader(401)
			}
		case "/ticket":
			if r.Header.Get("x-csrf-token") == "" {
				w.Header().Set("x-csrf-token", "csrf-123")
				w.WriteHeader(403)
				return
			}
			w.Header().Set("rbx-authentication-ticket", "TICKET-XYZ-999")
			w.WriteHeader(200)
		}
	}))
	defer ts.Close()
	vault.authCheckURL = ts.URL + "/auth"
	vault.authTicketURL = ts.URL + "/ticket"

	c1 := "_|WARNING:-DO-NOT-SHARE-THIS.--VALIDTOKEN_012345678901234567890123456789"
	c2 := "_|WARNING:-DO-NOT-SHARE-THIS.--DEADTOKEN_012345678901234567890123456789"
	res := vault.ImportCookies(c1+"\n"+c2, "Main account", "Team Alpha", false)
	if res.Added != 2 {
		t.Fatalf("expected 2 added, got %+v", res)
	}

	views, _ := vault.ListWithLiveState()
	for _, av := range views {
		if av.ID != "leg1" {
			_, _ = vault.CheckAccount(av.ID)
		}
	}
	views, counts := vault.ListWithLiveState()
	if counts.Active != 2 || counts.Dead != 1 {
		t.Fatalf("expected 2 active & 1 dead, got %+v", counts)
	}

	// Bulk Username Search (exact + missing + contains)
	bsExact := vault.BulkSearchUsernames("hardlinegame14837, legacy_farm_01:pass, missing_user_99", "exact")
	if bsExact.MatchedCount != 2 || bsExact.NotFoundCount != 1 || bsExact.NotFound[0] != "missing_user_99" {
		t.Fatalf("unexpected exact bulk search: %+v", bsExact)
	}
	bsPartial := vault.BulkSearchUsernames("hardline", "contains")
	if bsPartial.MatchedCount != 1 || bsPartial.MatchedUsernames[0] != "hardlinegame14837" {
		t.Fatalf("unexpected contains bulk search: %+v", bsPartial)
	}

	// Lock -> verify accounts hidden & wrong passcode fails -> Unlock -> ChangePasscode
	vault.Lock()
	lockedViews, _ := vault.ListWithLiveState()
	if len(lockedViews) != 0 {
		t.Fatalf("expected 0 views while locked, got %d", len(lockedViews))
	}
	if err := vault.Unlock("WrongPin"); err == nil {
		t.Fatalf("expected error on wrong passcode")
	}
	if err := vault.Unlock("PinRahasia99"); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	if err := vault.ChangePasscode("PinRahasia99", "NewStrongPin2026"); err != nil {
		t.Fatalf("ChangePasscode failed: %v", err)
	}
	vault.Lock()
	if err := vault.Unlock("NewStrongPin2026"); err != nil {
		t.Fatalf("Unlock with new passcode failed: %v", err)
	}

	// Verify group CRUD + persistence
	summaries := vault.ComputeGroupSummaries(views)
	var teamAlpha GroupSummary
	for _, s := range summaries {
		if s.Name == "Team Alpha" {
			teamAlpha = s
		}
	}
	renamed, err := vault.CreateOrUpdateGroup(teamAlpha.ID, "Main Farm", "#4ade80", "2753915549", "")
	if err != nil || renamed.Name != "Main Farm" {
		t.Fatalf("rename group failed: %+v err=%v", renamed, err)
	}
	if err := vault.DeleteGroup(renamed.ID); err != nil {
		t.Fatalf("delete group failed: %v", err)
	}

	ticket, err := vault.GetAuthTicket(c1)
	if err != nil || ticket != "TICKET-XYZ-999" {
		t.Fatalf("unexpected ticket=%q err=%v", ticket, err)
	}
	uri, err := BuildRobloxPlayerURI(ticket, "2753915549", "job-abc", "")
	if err != nil || !strings.Contains(uri, "gameinfo:TICKET-XYZ-999") || !strings.Contains(uri, "RequestGameJob") {
		t.Fatalf("unexpected launch URI: %s (err=%v)", uri, err)
	}

	// Verify v2.6 real-time OFFLINE label, AnyValidCookie, Backup/Restore, and Portable Migration
	viewsAfter, _ := vault.ListWithLiveState()
	foundOffline := false
	for _, av := range viewsAfter {
		if av.Username == "hardlinegame14837" {
			if av.StatusLabel != "OFFLINE" {
				t.Fatalf("expected OFFLINE status label when not running, got %q", av.StatusLabel)
			}
			foundOffline = true
		}
	}
	if !foundOffline {
		t.Fatalf("expected hardlinegame14837 in views")
	}
	if gotCookie := vault.AnyValidCookie(); gotCookie == "" {
		t.Fatalf("expected AnyValidCookie to return a non-empty cookie while unlocked")
	}

	backupBytes, err := vault.ReadEncryptedBackup()
	if err != nil || len(backupBytes) < 40 {
		t.Fatalf("ReadEncryptedBackup failed: len=%d err=%v", len(backupBytes), err)
	}
	if err := vault.RestoreEncryptedBackup([]byte(`{"version":1}`)); err == nil {
		t.Fatalf("expected RestoreEncryptedBackup to reject invalid version")
	}
	if err := vault.RestoreEncryptedBackup(backupBytes); err != nil {
		t.Fatalf("RestoreEncryptedBackup failed: %v", err)
	}
	if vault.IsUnlocked() {
		t.Fatalf("expected vault to lock immediately after RestoreEncryptedBackup")
	}
	if err := vault.Unlock("NewStrongPin2026"); err != nil {
		t.Fatalf("Unlock after restore failed: %v", err)
	}

	portableExeDir := t.TempDir()
	portableDataDir, err := vault.MigrateToPortable(portableExeDir)
	if err != nil {
		t.Fatalf("MigrateToPortable failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(portableDataDir, "vault.enc.json")); err != nil {
		t.Fatalf("expected vault.enc.json in portable data dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(portableExeDir, "portable.mode")); err != nil {
		t.Fatalf("expected portable.mode marker file: %v", err)
	}

	// Verify v2.8 exact-prefix Window Title match (prevents farm1 matching farm10 [PID 999]!)
	if !matchWindowTitleExact("farm1 [PID 1234]", "farm1") {
		t.Fatalf("expected farm1 to match 'farm1 [PID 1234]'")
	}
	if matchWindowTitleExact("farm10 [PID 1234]", "farm1") {
		t.Fatalf("farm1 must NOT false-match 'farm10 [PID 1234]'")
	}

	// Verify Duplicate Account cleaner
	vault.mu.Lock()
	vault.records = append(vault.records, AccountRecord{
		ID: "dup_copy", Username: "hardlinegame14837", UserID: 999111, BaseStatus: "dead", CookieHash: "dup123",
	})
	vault.mu.Unlock()
	if removedDup := vault.RemoveDuplicateAccounts(); removedDup != 1 {
		t.Fatalf("expected 1 duplicate removed, got %d", removedDup)
	}

	// Verify ChangePasscode creates rolling backup safely without deadlock
	if err := vault.ChangePasscode("NewStrongPin2026", "PinV28Safe!"); err != nil {
		t.Fatalf("ChangePasscode v2.8 failed: %v", err)
	}
	snaps := vault.ListRollingBackups()
	if len(snaps) == 0 {
		t.Fatalf("expected rolling backup snapshots after operations")
	}
}
