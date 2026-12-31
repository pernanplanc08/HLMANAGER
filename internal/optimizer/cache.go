package optimizer

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CacheCleanReport summarizes what CleanRobloxCache safely removed on disk.
type CacheCleanReport struct {
	RemovedFiles     int     `json:"removedFiles"`
	FreedBytes       int64   `json:"freedBytes"`
	FreedMB          float64 `json:"freedMB"`
	CookiesCleared   int     `json:"cookiesCleared"`
	LogsCleared      int     `json:"logsCleared"`
	HttpCacheCleared int     `json:"httpCacheCleared"`
}

// CleanRobloxCache safely removes stale Roblox disk caches without disrupting running clients:
//  1. Stale %LOCALAPPDATA%\Roblox\LocalStorage\RobloxCookies.dat (+ .bak / -journal / -wal / -shm)
//  2. Old Roblox log files (%LOCALAPPDATA%\Roblox\logs\*.log) older than maxLogAge (default 24h)
//  3. Cached HTTP textures/assets under %TEMP%\Roblox\http
//
// Files currently locked by an active RobloxPlayerBeta.exe process are skipped silently.
func CleanRobloxCache(localAppData, tempDir string, maxLogAge time.Duration) CacheCleanReport {
	var rep CacheCleanReport
	if maxLogAge <= 0 {
		maxLogAge = 24 * time.Hour
	}

	removeSafe := func(p string) (bool, int64) {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			return false, 0
		}
		sz := st.Size()
		if err := os.Remove(p); err != nil {
			return false, 0
		}
		return true, sz
	}

	// 1. Stale RobloxCookies.dat family
	if base := strings.TrimSpace(localAppData); base != "" {
		lsDir := filepath.Join(base, "Roblox", "LocalStorage")
		for _, name := range []string{
			"RobloxCookies.dat",
			"RobloxCookies.dat.bak",
			"RobloxCookies.dat-journal",
			"RobloxCookies.dat-wal",
			"RobloxCookies.dat-shm",
		} {
			if ok, sz := removeSafe(filepath.Join(lsDir, name)); ok {
				rep.CookiesCleared++
				rep.RemovedFiles++
				rep.FreedBytes += sz
			}
		}

		// 2. Old Roblox logs (> maxLogAge so active session telemetry logs stay untouched)
		logsDir := filepath.Join(base, "Roblox", "logs")
		if entries, err := os.ReadDir(logsDir); err == nil {
			cutoff := time.Now().Add(-maxLogAge)
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				name := strings.ToLower(ent.Name())
				if !strings.HasSuffix(name, ".log") && !strings.HasSuffix(name, ".txt") {
					continue
				}
				info, ierr := ent.Info()
				if ierr != nil || info.ModTime().After(cutoff) {
					continue
				}
				if ok, sz := removeSafe(filepath.Join(logsDir, ent.Name())); ok {
					rep.LogsCleared++
					rep.RemovedFiles++
					rep.FreedBytes += sz
				}
			}
		}
	}

	// 3. Roblox HTTP disk cache (%TEMP%\Roblox\http)
	if td := strings.TrimSpace(tempDir); td != "" {
		httpDir := filepath.Join(td, "Roblox", "http")
		if st, err := os.Stat(httpDir); err == nil && st.IsDir() {
			_ = filepath.WalkDir(httpDir, func(path string, d os.DirEntry, walkErr error) error {
				if walkErr != nil || d.IsDir() {
					return nil
				}
				if ok, sz := removeSafe(path); ok {
					rep.HttpCacheCleared++
					rep.RemovedFiles++
					rep.FreedBytes += sz
				}
				return nil
			})
		}
	}

	rep.FreedMB = float64(rep.FreedBytes) / (1024.0 * 1024.0)
	return rep
}

// CleanRobloxCache runs CleanRobloxCache using standard Windows LOCALAPPDATA & TEMP directories and logs the result.
// Guarded by an atomic single-flight lock so watchdog, auto-rejoin, and remote triggers never collide.
func (e *Engine) CleanRobloxCache() CacheCleanReport {
	if !e.cleanInFlight.CompareAndSwap(false, true) {
		return CacheCleanReport{}
	}
	defer e.cleanInFlight.Store(false)

	localApp := os.Getenv("LOCALAPPDATA")
	tempDir := os.TempDir()
	rep := CleanRobloxCache(localApp, tempDir, 24*time.Hour)
	if rep.RemovedFiles > 0 {
		e.Log("info", "Bersihkan Cache Roblox selesai: %d file dihapus (%.1f MB dibebaskan; cookies=%d, log lama=%d, http=%d).",
			rep.RemovedFiles, rep.FreedMB, rep.CookiesCleared, rep.LogsCleared, rep.HttpCacheCleared)
	} else {
		e.Log("info", "Bersihkan Cache Roblox: sudah bersih (tidak ada file cache lama yang perlu dihapus).")
	}
	return rep
}
