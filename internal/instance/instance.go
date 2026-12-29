package instance

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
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

const AppVersion = "4.1.0"

// globalLockDir holds port-scoped cross-mode active locks (e.g. %TEMP%/hlmanager-active-17964.lock)
// so migrating from AppData RoScale64.exe to Portable HLMANAGER.exe on the same port hands off cleanly
// while intentional multi-port instances (--port=17965) do not collide.
var globalLockDir = os.TempDir()

func globalLockPathForPort(port int) string {
	if globalLockDir == "" {
		return ""
	}
	if port <= 0 {
		port = 17964
	}
	return filepath.Join(globalLockDir, fmt.Sprintf("hlmanager-active-%d.lock", port))
}

// LockInfo is written to <appDir>/instance.lock and globalLockPathForPort(info.Port) while HLMANAGER is running.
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

// VerifySHA256 verifies raw bytes against an expected hex SHA-256 digest (case-insensitive).
func VerifySHA256(data []byte, expectedHex string) error {
	want := strings.ToLower(strings.TrimSpace(expectedHex))
	if want == "" {
		return nil
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != want {
		return fmt.Errorf("verifikasi SHA-256 gagal (diharapkan %s, didapat %s)", want[:12], got[:12])
	}
	return nil
}

// ParseSHA256Sums extracts the expected SHA-256 hex for targetFile from a standard SHA256SUMS.txt file.
func ParseSHA256Sums(sumsText, targetFile string) string {
	want := strings.ToLower(filepath.Base(strings.TrimSpace(targetFile)))
	for _, line := range strings.Split(strings.ReplaceAll(sumsText, "\r\n", "\n"), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		name := strings.ToLower(filepath.Base(strings.TrimPrefix(fields[1], "*")))
		if len(hash) == 64 && name == want {
			return hash
		}
	}
	return ""
}

// CompareVersion compares two semver strings like "2.8.0" vs "2.7.0".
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

func writeAtomicLock(path string, b []byte) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// WriteLock persists the active instance lock atomically in both appDir and port-scoped global pointer.
func WriteLock(appDir string, info LockInfo) error {
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomicLock(lockPath(appDir), b); err != nil {
		return err
	}
	_ = writeAtomicLock(globalLockPathForPort(info.Port), b)
	return nil
}

func removeLockIfOwned(path, token string) {
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var info LockInfo
	if json.Unmarshal(raw, &info) != nil || info.Token == token {
		_ = os.Remove(path)
	}
}

// RemoveLock removes instance.lock and port-scoped global pointer if they still belong to this instance's token.
func RemoveLock(appDir string, port int, token string) {
	removeLockIfOwned(lockPath(appDir), token)
	removeLockIfOwned(globalLockPathForPort(port), token)
}

func checkSingleLockFile(path, currentVersion string, forceReplace bool) (existingURL string, shouldExit bool, handedOff bool, err error) {
	if path == "" {
		return "", false, false, nil
	}
	raw, rerr := os.ReadFile(path)
	if rerr != nil {
		return "", false, false, nil
	}
	var info LockInfo
	if json.Unmarshal(raw, &info) != nil || strings.TrimSpace(info.URL) == "" {
		_ = os.Remove(path)
		return "", false, false, nil
	}

	client := &http.Client{Timeout: 1200 * time.Millisecond}
	resp, perr := client.Get(strings.TrimRight(info.URL, "/") + "/api/system/ping")
	if perr != nil {
		_ = os.Remove(path)
		return "", false, false, nil
	}
	var ping PingResponse
	_ = json.NewDecoder(resp.Body).Decode(&ping)
	_ = resp.Body.Close()

	if !ping.OK {
		_ = os.Remove(path)
		return "", false, false, nil
	}

	runningVer := ping.Version
	if runningVer == "" {
		runningVer = info.Version
	}

	if !forceReplace && CompareVersion(currentVersion, runningVer) <= 0 {
		return info.URL, true, false, nil
	}

	body, _ := json.Marshal(map[string]string{
		"token":      info.Token,
		"newVersion": currentVersion,
	})
	hResp, herr := client.Post(strings.TrimRight(info.URL, "/")+"/api/system/handoff", "application/json", bytes.NewReader(body))
	if herr != nil {
		return info.URL, false, false, fmt.Errorf("gagal mengirim handoff ke versi lama (%s): %w", runningVer, herr)
	}
	_ = hResp.Body.Close()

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

// CheckExistingOrHandoff prevents duplicate HLMANAGER instances from colliding on port or vault files,
// even when transitioning across AppData vs Portable directories on the same port.
func CheckExistingOrHandoff(appDir, currentVersion string, targetPort int, forceReplace bool) (existingURL string, shouldExit bool, handedOff bool, err error) {
	paths := []string{lockPath(appDir)}
	gp := globalLockPathForPort(targetPort)
	if gp != "" && filepath.Clean(gp) != filepath.Clean(lockPath(appDir)) {
		paths = append(paths, gp)
	}
	for _, p := range paths {
		u, exit, ho, e := checkSingleLockFile(p, currentVersion, forceReplace)
		if exit || ho || e != nil {
			return u, exit, ho, e
		}
	}
	return "", false, false, nil
}

// BuildSelfUpdateSwapScript creates a Windows batch script that swaps newExePath over currentExePath
// (keeping .old backup), starts the new executable with -replace, waits 5 seconds, and automatically
// rolls back to .old if the new executable exits/crashes immediately.
func BuildSelfUpdateSwapScript(currentExePath, newExePath string) string {
	oldPath := currentExePath + ".old"
	exeName := filepath.Base(currentExePath)
	return fmt.Sprintf("@echo off\r\n"+
		"timeout /t 2 /nobreak >nul\r\n"+
		"if exist \"%s\" del /f /q \"%s\" >nul 2>&1\r\n"+
		"move /y \"%s\" \"%s\" >nul 2>&1\r\n"+
		"move /y \"%s\" \"%s\" >nul 2>&1\r\n"+
		"start \"\" \"%s\" -replace -no-open\r\n"+
		"timeout /t 5 /nobreak >nul\r\n"+
		"tasklist /FI \"IMAGENAME eq %s\" 2>nul | find /I \"%s\" >nul\r\n"+
		"if errorlevel 1 (\r\n"+
		"  if exist \"%s\" (\r\n"+
		"    move /y \"%s\" \"%s\" >nul 2>&1\r\n"+
		"    start \"\" \"%s\" -replace -no-open\r\n"+
		"  )\r\n"+
		")\r\n"+
		"del /f /q \"%%~f0\" >nul 2>&1\r\n",
		oldPath, oldPath,
		currentExePath, oldPath,
		newExePath, currentExePath,
		currentExePath,
		exeName, exeName,
		oldPath,
		oldPath, currentExePath,
		currentExePath,
	)
}

// LaunchSelfUpdateSwap writes the Windows swap+auto-rollback helper and launches it detached.
func LaunchSelfUpdateSwap(currentExePath, newExePath string) error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("auto-swap .exe hanya berjalan di Windows")
	}
	if _, err := os.Stat(newExePath); err != nil {
		return fmt.Errorf("file update baru tidak ditemukan: %w", err)
	}
	scriptPath := filepath.Join(filepath.Dir(currentExePath), ".hlmanager-update-swap.cmd")
	script := BuildSelfUpdateSwapScript(currentExePath, newExePath)
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		return err
	}
	cmd := exec.Command("cmd.exe", "/C", scriptPath)
	return cmd.Start()
}
