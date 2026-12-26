package instance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCompareVersion(t *testing.T) {
	if CompareVersion("2.9.0", "2.8.0") != 1 {
		t.Fatalf("expected 2.9.0 > 2.8.0")
	}
	if CompareVersion("v2.9.0", "2.9.0") != 0 {
		t.Fatalf("expected v2.9.0 == 2.9.0")
	}
	if CompareVersion("2.8.9", "2.9.0") != -1 {
		t.Fatalf("expected 2.8.9 < 2.9.0")
	}
}

func TestBuildSelfUpdateSwapScriptRollback(t *testing.T) {
	script := BuildSelfUpdateSwapScript(`C:\HLMANAGER\HLMANAGER.exe`, `C:\HLMANAGER\HLMANAGER.new.exe`)
	for _, want := range []string{"tasklist", "if errorlevel 1", "HLMANAGER.exe.old", "-replace -no-open"} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected swap script to contain %q, got:\n%s", want, script)
		}
	}
}

func TestSHA256VerificationAndSumsParser(t *testing.T) {
	sample := []byte("HLMANAGER binary test bytes")
	sum := sha256.Sum256(sample)
	hexSum := hex.EncodeToString(sum[:])

	sumsFile := hexSum + "  HLMANAGER.exe\n" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  other.exe\n"
	parsed := ParseSHA256Sums(sumsFile, "HLMANAGER.exe")
	if parsed != hexSum {
		t.Fatalf("expected %s, got %s", hexSum, parsed)
	}
	if err := VerifySHA256(sample, parsed); err != nil {
		t.Fatalf("expected valid sha256, got err: %v", err)
	}
	if err := VerifySHA256(sample, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatalf("expected sha256 mismatch error")
	}
}

func TestSingleInstanceAndCrossDirGlobalHandoff(t *testing.T) {
	origGlobalDir := globalLockDir
	globalLockDir = t.TempDir()
	defer func() { globalLockDir = origGlobalDir }()

	oldAppDataDir := t.TempDir()
	newPortableDir := t.TempDir()
	tok := GenerateToken()
	var handedOff atomic.Bool
	var srv *httptest.Server

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/system/ping":
			if handedOff.Load() {
				w.WriteHeader(503)
				return
			}
			_ = json.NewEncoder(w).Encode(PingResponse{OK: true, App: "HLMANAGER", Version: "2.8.0", PID: 1234, URL: srv.URL})
		case "/api/system/handoff":
			var body struct {
				Token string `json:"token"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Token != tok {
				w.WriteHeader(403)
				return
			}
			handedOff.Store(true)
			w.WriteHeader(200)
			go srv.Close()
		}
	}))
	defer srv.Close()

	// Old version wrote lock in AppData dir + port-scoped global pointer (17964)
	if err := WriteLock(oldAppDataDir, LockInfo{PID: 1234, Port: 17964, Version: "2.8.0", URL: srv.URL, Token: tok}); err != nil {
		t.Fatal(err)
	}

	// 0) Intentional different port (18965) in another directory does NOT collide with 17964!
	_, shouldExit, didHandoff, err := CheckExistingOrHandoff(newPortableDir, "2.8.0", 18965, false)
	if err != nil || shouldExit || didHandoff {
		t.Fatalf("expected different port to coexist cleanly: exit=%v handoff=%v err=%v", shouldExit, didHandoff, err)
	}

	// 1) Same version from DIFFERENT dir (Portable) on SAME port (17964) detects running instance & exits cleanly!
	url, shouldExit, didHandoff, err := CheckExistingOrHandoff(newPortableDir, "2.8.0", 17964, false)
	if err != nil || !shouldExit || didHandoff || url != srv.URL {
		t.Fatalf("expected cross-dir same-version to exit cleanly: url=%q exit=%v handoff=%v err=%v", url, shouldExit, didHandoff, err)
	}

	// 2) Newer version (2.9.0) from Portable dir on SAME port (17964) triggers graceful handoff of old AppData instance!
	_, shouldExit, didHandoff, err = CheckExistingOrHandoff(newPortableDir, "2.9.0", 17964, false)
	if err != nil || shouldExit || !didHandoff || !handedOff.Load() {
		t.Fatalf("expected cross-dir newer version handoff: exit=%v handoff=%v atomic=%v err=%v", shouldExit, didHandoff, handedOff.Load(), err)
	}
}
