package instance

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const AppVersion = "2.7.0"

// LockInfo is written to <appDir>/instance.lock while HLMANAGER is running.
type LockInfo struct {
	PID       int    `json:"pid"`
	Port      int    `json:"port"`
	Version   string `json:"version"`
	URL       string `json:"url"`
	Token     string `json:"token"`
	StartedAt string `json:"startedAt"`
}

// PingResponse is returned by GET /api/system/ping.
type PingResponse struct {
	OK      bool   `json:"ok"`
	App     string `json:"app"`
	Version string `json:"version"`
	PID     int    `json:"pid"`
	URL     string `json:"url"`
}

func GenerateToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// CompareVersion compares two semver strings like "2.7.0" vs "2.6.0".
// Returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareVersion(a, b string) int {
	pa := parseVer(a)
	pb := parseVer(b)
	for i := 0; i < 3; i++ {
		if pa[i] > pb[i] {
			return 1
		}
		if pa[i] < pb[i] {
			return -1
		}
	}
	return 0
}

func parseVer(v string) [3]int {
	v = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(v), "v"))
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < len(parts) && i < 3; i++ {
		n, _ := strconv.Atoi(strings.TrimSpace(parts[i]))
		out[i] = n
	}
	return out
}

func lockPath(appDir string) string {
	return filepath.Join(appDir, "instance.lock")
}

// WriteLock persists the active instance lock atomically.
func WriteLock(appDir string, info LockInfo) error {
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp := lockPath(appDir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, lockPath(appDir))
}

// RemoveLock removes instance.lock only if it still belongs to this instance's token.
func RemoveLock(appDir, token string) {
	raw, err := os.ReadFile(lockPath(appDir))
	if err != nil {
		return
	}
	var info LockInfo
	if json.Unmarshal(raw, &info) != nil || info.Token == token {
		_ = os.Remove(lockPath(appDir))
	}
}

// CheckExistingOrHandoff prevents duplicate HLMANAGER instances from colliding on vault/config files.
// - If an existing instance of the SAME or NEWER version is alive and forceReplace==false -> returns shouldExit=true and existingURL.
// - If an existing instance of an OLDER version is alive (or forceReplace==true) -> sends graceful /api/system/handoff
//   so the old instance exits WITHOUT killing Roblox, waits for it to release the port, and returns handedOff=true.
func CheckExistingOrHandoff(appDir, currentVersion string, forceReplace bool) (existingURL string, shouldExit bool, handedOff bool, err error) {
	raw, rerr := os.ReadFile(lockPath(appDir))
	if rerr != nil {
		return "", false, false, nil
	}
	var info LockInfo
	if json.Unmarshal(raw, &info) != nil || strings.TrimSpace(info.URL) == "" {
		_ = os.Remove(lockPath(appDir))
		return "", false, false, nil
	}

	client := &http.Client{Timeout: 1200 * time.Millisecond}
	resp, perr := client.Get(strings.TrimRight(info.URL, "/") + "/api/system/ping")
	if perr != nil {
		// Stale lock file from crashed/killed previous run
		_ = os.Remove(lockPath(appDir))
		return "", false, false, nil
	}
	var ping PingResponse
	_ = json.NewDecoder(resp.Body).Decode(&ping)
	_ = resp.Body.Close()

	if !ping.OK {
		_ = os.Remove(lockPath(appDir))
		return "", false, false, nil
	}

	runningVer := ping.Version
	if runningVer == "" {
		runningVer = info.Version
	}

	// Same or newer version already running -> focus existing UI & exit!
	if !forceReplace && CompareVersion(currentVersion, runningVer) <= 0 {
		return info.URL, true, false, nil
	}

	// Newer version (or explicit -replace) -> ask old instance for graceful handoff (keeps Roblox alive!)
	body, _ := json.Marshal(map[string]string{
		"token":      info.Token,
		"newVersion": currentVersion,
	})
	hResp, herr := client.Post(strings.TrimRight(info.URL, "/")+"/api/system/handoff", "application/json", bytes.NewReader(body))
	if herr != nil {
		return info.URL, false, false, fmt.Errorf("gagal mengirim handoff ke versi lama (%s): %w", runningVer, herr)
	}
	_ = hResp.Body.Close()

	// Wait up to 4.5s for old instance to release port cleanly
	deadline := time.Now().Add(4500 * time.Millisecond)
	for time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		r2, err2 := client.Get(strings.TrimRight(info.URL, "/") + "/api/system/ping")
		if err2 != nil {
			return "", false, true, nil
		}
		_ = r2.Body.Close()
	}
	return "", false, true, nil
}

// LaunchSelfUpdateSwap writes a small Windows batch helper that waits for the current process to exit,
// swaps newExePath over currentExePath (keeping .old backup), and relaunches with -replace.
func LaunchSelfUpdateSwap(currentExePath, newExePath string) error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("auto-swap .exe hanya berjalan di Windows")
	}
	if _, err := os.Stat(newExePath); err != nil {
		return fmt.Errorf("file update baru tidak ditemukan: %w", err)
	}
	scriptPath := filepath.Join(filepath.Dir(currentExePath), ".hlmanager-update-swap.cmd")
	oldPath := currentExePath + ".old"
	script := fmt.Sprintf("@echo off\r\n"+
		"timeout /t 2 /nobreak >nul\r\n"+
		"if exist \"%s\" del /f /q \"%s\" >nul 2>&1\r\n"+
		"move /y \"%s\" \"%s\" >nul 2>&1\r\n"+
		"move /y \"%s\" \"%s\" >nul 2>&1\r\n"+
		"start \"\" \"%s\" -replace\r\n"+
		"del /f /q \"%%~f0\" >nul 2>&1\r\n",
		oldPath, oldPath, currentExePath, oldPath, newExePath, currentExePath, currentExePath)
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		return err
	}
	cmd := exec.Command("cmd.exe", "/C", scriptPath)
	return cmd.Start()
}
