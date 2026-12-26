package rambridge

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"roscale64/internal/config"
	"roscale64/internal/optimizer"
)

func TestEnableRAMWebServerInIniAndCheckStatus(t *testing.T) {
	tmp := t.TempDir()
	ini := "[Developer]\r\nDevMode=true\r\nEnableWebServer=false\r\n[WebServer]\r\nAllowGetAccounts=false\r\nAllowLaunchAccount=false\r\n"
	iniPath := filepath.Join(tmp, "RAMSettings.ini")
	if err := os.WriteFile(iniPath, []byte(ini), 0o644); err != nil {
		t.Fatal(err)
	}

	store := config.NewStore(tmp)
	engine := optimizer.NewEngine(store)
	bridge := NewBridge(store, engine)

	if _, err := bridge.EnableRAMWebServerInIni(tmp); err != nil {
		t.Fatalf("EnableRAMWebServerInIni failed: %v", err)
	}
	updated, _ := os.ReadFile(iniPath)
	s := string(updated)
	for _, want := range []string{"EnableWebServer=true", "AllowGetAccounts=true", "AllowLaunchAccount=true"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in updated RAMSettings.ini:\n%s", want, s)
		}
	}
	if _, err := os.Stat(iniPath + ".roscale64.bak"); err != nil {
		t.Fatalf("expected backup file: %v", err)
	}

	// Mock RAM WebServer
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/GetAccounts" {
			_, _ = w.Write([]byte("UserAlpha, UserBeta, UserGamma"))
			return
		}
		w.WriteHeader(404)
	}))
	defer ts.Close()

	u, _ := url.Parse(ts.URL)
	port, _ := strconv.Atoi(u.Port())
	_ = store.Update(func(c *config.Config) {
		c.RAMHost = u.Hostname()
		c.RAMPort = port
	})

	st := bridge.CheckStatus()
	if !st.Connected || st.AccountCount != 3 {
		t.Fatalf("unexpected RAM status: %+v", st)
	}
}
