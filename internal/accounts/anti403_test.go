package accounts

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/optimizer"
	"roscale64/internal/winapi"
)

func TestClearStaleRobloxCookies(t *testing.T) {
	tmp := t.TempDir()
	lsDir := filepath.Join(tmp, "Roblox", "LocalStorage")
	if err := os.MkdirAll(lsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cookieDat := filepath.Join(lsDir, "RobloxCookies.dat")
	cookieBak := filepath.Join(lsDir, "RobloxCookies.dat.bak")
	keepFile := filepath.Join(lsDir, "appStorage.json")
	for _, p := range []string{cookieDat, cookieBak, keepFile} {
		if err := os.WriteFile(p, []byte("test"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	removed := ClearStaleRobloxCookies(tmp)
	if removed != 2 {
		t.Fatalf("expected 2 cookie files removed, got %d", removed)
	}
	if _, err := os.Stat(cookieDat); !os.IsNotExist(err) {
		t.Fatalf("RobloxCookies.dat should be deleted")
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("appStorage.json must NOT be deleted: %v", err)
	}
}

func TestGetAuthTicketRetriesTransient403And429(t *testing.T) {
	var calls int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		// Call 1: transient 429 rate-limit before CSRF
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		// Call 2: 403 returning CSRF token
		if r.Header.Get("x-csrf-token") == "" {
			w.Header().Set("x-csrf-token", "CSRF-TOKEN-1")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		// Call 3: first attempt with CSRF hits transient 403 (WAF / rotated CSRF)
		if n == 3 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		// Subsequent attempt succeeds
		w.Header().Set("rbx-authentication-ticket", "AUTH-TICKET-OK-999")
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	dir := t.TempDir()
	store := config.NewStore(dir)
	eng := optimizer.NewEngine(store)
	v := NewVault(dir, store, eng, mutex.NewHolder())
	v.authTicketURL = ts.URL
	v.authRetryBackoffs = []time.Duration{5 * time.Millisecond, 5 * time.Millisecond}

	ticket, err := v.GetAuthTicket("FAKE_COOKIE_VALID")
	if err != nil {
		t.Fatalf("expected GetAuthTicket to recover after transient 429/403, got err: %v", err)
	}
	if ticket != "AUTH-TICKET-OK-999" {
		t.Fatalf("unexpected ticket: %q", ticket)
	}

	// Verify 401 fails fast without retrying
	var calls401 int32
	ts401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls401, 1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer ts401.Close()

	v.authTicketURL = ts401.URL
	if _, err := v.GetAuthTicket("EXPIRED"); err == nil {
		t.Fatalf("expected error on HTTP 401")
	}
	if atomic.LoadInt32(&calls401) != 1 {
		t.Fatalf("expected 401 to fail immediately in 1 call, got %d", calls401)
	}
}

func TestSweepRobloxErrorDialogsDismissesUnbindsAndClearsCookies(t *testing.T) {
	dir := t.TempDir()
	localApp := t.TempDir()
	lsDir := filepath.Join(localApp, "Roblox", "LocalStorage")
	_ = os.MkdirAll(lsDir, 0o755)
	cookieDat := filepath.Join(lsDir, "RobloxCookies.dat")
	_ = os.WriteFile(cookieDat, []byte("stale"), 0o600)

	store := config.NewStore(dir)
	eng := optimizer.NewEngine(store)
	v := NewVault(dir, store, eng, mutex.NewHolder())
	v.robloxLocalAppData = localApp
	v.records = []AccountRecord{{ID: "acc1", Username: "FarmAlt01"}}
	v.bindings["acc1"] = &runtimeBinding{PID: 4242, PlaceID: "123456", Source: "HLM"}
	v.lastTargets["acc1"] = DirectWaveRequest{AccountIDs: []string{"acc1"}, PlaceID: "123456"}

	var dismissed []winapi.RobloxErrorDialog
	v.findErrorDialogsFn = func() []winapi.RobloxErrorDialog {
		return []winapi.RobloxErrorDialog{
			{
				HWND:    999,
				PID:     4242,
				ExeName: "RobloxPlayerBeta.exe",
				Title:   "Authentication Failed",
				Body:    "Error Code: 403\nAn error was encountered during authentication.",
				Code:    "403",
			},
		}
	}
	v.dismissErrorDialogFn = func(d winapi.RobloxErrorDialog) error {
		dismissed = append(dismissed, d)
		return nil
	}

	found := v.SweepRobloxErrorDialogs()
	if len(found) != 1 || len(dismissed) != 1 {
		t.Fatalf("expected 1 dialog dismissed, got found=%d dismissed=%d", len(found), len(dismissed))
	}
	if _, err := os.Stat(cookieDat); !os.IsNotExist(err) {
		t.Fatalf("expected RobloxCookies.dat to be removed on Error 403 sweep")
	}
	v.mu.Lock()
	_, stillBound := v.bindings["acc1"]
	discAt, hasDisc := v.disconnectedAt["acc1"]
	v.mu.Unlock()
	if stillBound {
		t.Fatalf("expected PID 4242 binding to be removed after Error 403 popup dismissal")
	}
	if !hasDisc || time.Since(discAt) < 10*time.Second {
		t.Fatalf("expected disconnectedAt to be backdated for fast Auto-Rejoin recovery, got %v", discAt)
	}
}
