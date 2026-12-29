package optimizer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanRobloxCachePreservesRecentLogsAndCleansStale(t *testing.T) {
	localApp := t.TempDir()
	tempDir := t.TempDir()

	// 1. LocalStorage: RobloxCookies.dat should be deleted; appStorage.json kept
	lsDir := filepath.Join(localApp, "Roblox", "LocalStorage")
	_ = os.MkdirAll(lsDir, 0o755)
	cookieFile := filepath.Join(lsDir, "RobloxCookies.dat")
	appStorage := filepath.Join(lsDir, "appStorage.json")
	_ = os.WriteFile(cookieFile, make([]byte, 1024), 0o600)
	_ = os.WriteFile(appStorage, []byte(`{"keep":true}`), 0o600)

	// 2. Logs: old log (>24h) removed; fresh log (<1h) preserved for telemetry!
	logsDir := filepath.Join(localApp, "Roblox", "logs")
	_ = os.MkdirAll(logsDir, 0o755)
	oldLog := filepath.Join(logsDir, "0.650_old.log")
	freshLog := filepath.Join(logsDir, "0.650_fresh.log")
	_ = os.WriteFile(oldLog, make([]byte, 4096), 0o600)
	_ = os.WriteFile(freshLog, []byte("live session"), 0o600)
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(oldLog, oldTime, oldTime)

	// 3. TEMP\Roblox\http cache files removed
	httpDir := filepath.Join(tempDir, "Roblox", "http", "sub")
	_ = os.MkdirAll(httpDir, 0o755)
	cacheFile := filepath.Join(httpDir, "asset_123.bin")
	_ = os.WriteFile(cacheFile, make([]byte, 8192), 0o600)

	rep := CleanRobloxCache(localApp, tempDir, 24*time.Hour)
	if rep.CookiesCleared != 1 {
		t.Fatalf("expected CookiesCleared=1, got %d", rep.CookiesCleared)
	}
	if rep.LogsCleared != 1 {
		t.Fatalf("expected LogsCleared=1, got %d", rep.LogsCleared)
	}
	if rep.HttpCacheCleared != 1 {
		t.Fatalf("expected HttpCacheCleared=1, got %d", rep.HttpCacheCleared)
	}
	if rep.RemovedFiles != 3 || rep.FreedBytes != 1024+4096+8192 {
		t.Fatalf("unexpected report totals: %+v", rep)
	}
	if _, err := os.Stat(appStorage); err != nil {
		t.Fatalf("appStorage.json must be preserved: %v", err)
	}
	if _, err := os.Stat(freshLog); err != nil {
		t.Fatalf("fresh log must be preserved for live telemetry: %v", err)
	}
	if _, err := os.Stat(oldLog); !os.IsNotExist(err) {
		t.Fatalf("old log should have been removed")
	}
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Fatalf("http cache file should have been removed")
	}
}
