package instance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestCompareVersion(t *testing.T) {
	if CompareVersion("2.7.0", "2.6.0") != 1 {
		t.Fatalf("expected 2.7.0 > 2.6.0")
	}
	if CompareVersion("v2.7.0", "2.7.0") != 0 {
		t.Fatalf("expected v2.7.0 == 2.7.0")
	}
	if CompareVersion("2.6.9", "2.7.0") != -1 {
		t.Fatalf("expected 2.6.9 < 2.7.0")
	}
}

func TestSingleInstanceAndVersionHandoff(t *testing.T) {
	dir := t.TempDir()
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
			_ = json.NewEncoder(w).Encode(PingResponse{OK: true, App: "HLMANAGER", Version: "2.6.0", PID: 1234, URL: srv.URL})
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

	if err := WriteLock(dir, LockInfo{PID: 1234, Port: 17964, Version: "2.6.0", URL: srv.URL, Token: tok}); err != nil {
		t.Fatal(err)
	}

	// 1) Same version -> shouldExit=true, does NOT kill running instance
	url, shouldExit, didHandoff, err := CheckExistingOrHandoff(dir, "2.6.0", false)
	if err != nil || !shouldExit || didHandoff || url != srv.URL {
		t.Fatalf("expected duplicate same-version to exit cleanly: url=%q exit=%v handoff=%v err=%v", url, shouldExit, didHandoff, err)
	}

	// 2) Newer version -> triggers graceful handoff!
	_, shouldExit, didHandoff, err = CheckExistingOrHandoff(dir, "2.7.0", false)
	if err != nil || shouldExit || !didHandoff || !handedOff.Load() {
		t.Fatalf("expected newer version handoff: exit=%v handoff=%v atomic=%v err=%v", shouldExit, didHandoff, handedOff.Load(), err)
	}
}
