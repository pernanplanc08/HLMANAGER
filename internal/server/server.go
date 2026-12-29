package server

import (
	"bytes"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"roscale64/internal/accounts"
	"roscale64/internal/cluster"
	"roscale64/internal/config"
	"roscale64/internal/instance"
	"roscale64/internal/mutex"
	"roscale64/internal/notify"
	"roscale64/internal/optimizer"
	"roscale64/internal/rambridge"
	"roscale64/internal/telemetry"
	"roscale64/internal/winapi"
)

//go:embed web/*
var webFS embed.FS

// UpdateInfo stores the latest cached GitHub release status for the app-style update banner.
type UpdateInfo struct {
	Available       bool   `json:"available"`
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion,omitempty"`
	ReleaseURL      string `json:"releaseUrl,omitempty"`
	ReleaseName     string `json:"releaseName,omitempty"`
	Channel         string `json:"channel,omitempty"`
	CanAutoDownload bool   `json:"canAutoDownload"`
	HasSHA256       bool   `json:"hasSha256"`
	CheckedAt       string `json:"checkedAt,omitempty"`
	AutoApplying    bool   `json:"autoApplying,omitempty"`
}

type Server struct {
	appDir       string
	localURL     string
	handoffToken string
	store        *config.Store
	engine       *optimizer.Engine
	holder       *mutex.Holder
	vault        *accounts.Vault
	tele         *telemetry.Manager
	bridge       *rambridge.Bridge
	cluster      *cluster.Manager
	notifier     *notify.Notifier
	sessions     *SessionManager
	mux          *http.ServeMux
	onClose      func()
	onHandoff    func()

	updateMu   sync.RWMutex
	updateInfo UpdateInfo
}

func (s *Server) getUpdateInfo() UpdateInfo {
	s.updateMu.RLock()
	defer s.updateMu.RUnlock()
	info := s.updateInfo
	if info.CurrentVersion == "" {
		info.CurrentVersion = instance.AppVersion
	}
	return info
}

func (s *Server) setUpdateInfo(info UpdateInfo) {
	s.updateMu.Lock()
	s.updateInfo = info
	s.updateMu.Unlock()
}

func New(appDir, localURL, handoffToken string, store *config.Store, engine *optimizer.Engine, holder *mutex.Holder, vault *accounts.Vault, tele *telemetry.Manager, bridge *rambridge.Bridge, clust *cluster.Manager, notifier *notify.Notifier, onClose, onHandoff func()) *Server {
	s := &Server{
		appDir:       appDir,
		localURL:     localURL,
		handoffToken: handoffToken,
		store:        store,
		engine:       engine,
		holder:       holder,
		vault:        vault,
		tele:         tele,
		bridge:       bridge,
		cluster:      clust,
		notifier:     notifier,
		sessions:     NewSessionManager(),
		mux:          http.NewServeMux(),
		onClose:      onClose,
		onHandoff:    onHandoff,
		updateInfo: UpdateInfo{
			CurrentVersion: instance.AppVersion,
		},
	}
	s.registerRoutes()
	return s
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func sanitizedConfig(c config.Config, isLocal bool) config.Config {
	// Never expose password hashes or salts over HTTP
	c.RemotePassHash = ""
	c.RemotePassSalt = ""
	if !isLocal {
		c.ClusterSecret = ""
		c.UpdateGitHubToken = ""
		c.TelegramBotToken = ""
		c.DiscordWebhookURL = ""
		c.RAMPassword = ""
	}
	return c
}

// Handler enforces strict localhost-only isolation by default.
// - POST /api/cluster/heartbeat is reachable by remote Workers (protected by HMAC-SHA256 + ClusterSecret).
// - When opt-in RemoteAccessEnabled is true with a configured password, remote browsers may access the
//   dashboard and operational APIs after session login, while sensitive endpoints remain STRICTLY localhost-only.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if s.engine != nil {
					s.engine.Log("error", "Panic tertangkap pada HTTP %s %s: %v", r.Method, r.URL.Path, rec)
				}
				writeErr(w, 500, "internal server error (pulih otomatis)")
			}
		}()
		if !isLoopbackRemote(r.RemoteAddr) {
			path := r.URL.Path
			if path == "/api/cluster/heartbeat" {
				s.mux.ServeHTTP(w, r)
				return
			}
			cfg := s.store.Get()
			if !cfg.RemoteAccessEnabled || cfg.RemotePassHash == "" {
				writeErr(w, http.StatusForbidden, "akses ditolak: Dashboard & Vault hanya dapat diakses dari localhost (127.0.0.1)")
				return
			}
			if isStrictLocalOnlyPath(path) {
				writeErr(w, http.StatusForbidden, "endpoint sensitif ini hanya dapat diakses langsung dari mesin lokal (127.0.0.1)")
				return
			}
			if !isRemotePublicPath(path) && !s.sessions.ValidateRequest(r, time.Now()) {
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"ok":                 false,
					"remoteAuthRequired": true,
					"error":              "Login remote diperlukan untuk mengakses dashboard ini.",
				})
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(dst)
}

func (s *Server) requireUnlocked(w http.ResponseWriter) bool {
	s.vault.CheckAutoLock()
	if !s.vault.IsUnlocked() {
		writeJSON(w, http.StatusLocked, map[string]any{
			"ok":     false,
			"locked": true,
			"error":  "Brankas terkunci. Masukkan kode enkripsi lokal terlebih dahulu.",
		})
		return false
	}
	s.vault.TouchActivity()
	return true
}

func (s *Server) authStatusPayload(r *http.Request) map[string]any {
	cfg := s.store.Get()
	isLocal := isLoopbackRemote(r.RemoteAddr)
	now := time.Now()
	clSnap := s.cluster.Snapshot()
	return map[string]any{
		"isLocal":             isLocal,
		"remoteAccessEnabled": cfg.RemoteAccessEnabled,
		"hasPassword":         cfg.RemotePassHash != "",
		"authenticated":       isLocal || s.sessions.ValidateRequest(r, now),
		"activeSessions":      s.sessions.ActiveCount(now),
		"remotePort":          clSnap.RemotePort,
		"tlsActive":           clSnap.TLSActive,
		"tlsFingerprint":      clSnap.TLSFingerprint,
		"remoteUrls":          clSnap.RemoteURLs,
	}
}

func (s *Server) registerRoutes() {
	// Static Web UI
	sub, _ := fs.Sub(webFS, "web")
	fileServer := http.FileServer(http.FS(sub))
	s.mux.Handle("/", fileServer)

	// Remote Dashboard Authentication Routes
	s.mux.HandleFunc("/api/auth/status", func(w http.ResponseWriter, r *http.Request) {
		res := s.authStatusPayload(r)
		res["ok"] = true
		writeJSON(w, 200, res)
	})

	s.mux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		cfg := s.store.Get()
		if !cfg.RemoteAccessEnabled || cfg.RemotePassHash == "" {
			writeErr(w, 403, "Akses Remote belum diaktifkan di mesin lokal.")
			return
		}
		ip := clientIPFromAddr(r.RemoteAddr)
		now := time.Now()
		if blocked, retrySec := s.sessions.CheckRateLimit(ip, now); blocked {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"ok":            false,
				"error":         fmt.Sprintf("Terlalu banyak percobaan salah. Coba lagi dalam %d detik.", retrySec),
				"retryAfterSec": retrySec,
			})
			return
		}
		var body struct {
			Password string `json:"password"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if !VerifyRemotePassword(body.Password, cfg.RemotePassHash, cfg.RemotePassSalt) {
			blocked, retrySec := s.sessions.RecordFailure(ip, now)
			s.engine.Log("warn", "Login Remote gagal dari %s.", ip)
			if blocked {
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"ok":            false,
					"error":         fmt.Sprintf("Password salah (5x). IP diblokir sementara %d detik.", retrySec),
					"retryAfterSec": retrySec,
				})
				return
			}
			writeErr(w, http.StatusUnauthorized, "Password login remote salah.")
			return
		}
		s.sessions.ResetFailures(ip)
		tok, exp := s.sessions.CreateSession(ip, r.UserAgent(), now)
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    tok,
			Path:     "/",
			Expires:  exp,
			MaxAge:   int(sessionTTL.Seconds()),
			HttpOnly: true,
			Secure:   r.TLS != nil,
			SameSite: http.SameSiteStrictMode,
		})
		s.engine.Log("info", "Login Remote berhasil dari %s.", ip)
		res := s.authStatusPayload(r)
		res["ok"] = true
		res["authenticated"] = true
		writeJSON(w, 200, res)
	})

	s.mux.HandleFunc("/api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		s.sessions.DeleteFromRequest(r)
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   r.TLS != nil,
			SameSite: http.SameSiteStrictMode,
		})
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/auth/logout-all", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) && !s.sessions.ValidateRequest(r, time.Now()) {
			writeErr(w, 401, "unauthorized")
			return
		}
		n := s.sessions.ClearAll()
		s.engine.Log("info", "Semua sesi Remote Dashboard (%d perangkat) telah dikeluarkan.", n)
		writeJSON(w, 200, map[string]any{"ok": true, "cleared": n})
	})

	s.mux.HandleFunc("/api/auth/config", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) {
			writeErr(w, 403, "hanya dapat diubah dari mesin lokal")
			return
		}
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Enabled    bool   `json:"enabled"`
			Password   string `json:"password"`
			RemotePort int    `json:"remotePort"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		cur := s.store.Get()
		newHash := cur.RemotePassHash
		newSalt := cur.RemotePassSalt
		if body.Password != "" {
			h, slt, err := HashRemotePassword(body.Password)
			if err != nil {
				writeErr(w, 400, err.Error())
				return
			}
			newHash, newSalt = h, slt
			s.sessions.ClearAll()
		}
		if body.Enabled && newHash == "" {
			writeErr(w, 400, "Atur Password Remote (minimal 6 karakter) terlebih dahulu sebelum mengaktifkan Akses Remote.")
			return
		}
		rPort := body.RemotePort
		if rPort <= 0 {
			rPort = cur.RemotePort
		}
		if rPort <= 0 {
			rPort = 17965
		}
		prevEnabled := cur.RemoteAccessEnabled
		prevPort := cur.RemotePort
		_ = s.store.Update(func(c *config.Config) {
			c.RemoteAccessEnabled = body.Enabled
			c.RemotePassHash = newHash
			c.RemotePassSalt = newSalt
			c.RemotePort = rPort
		})
		if !body.Enabled {
			s.sessions.ClearAll()
		}
		clSnap := s.cluster.Snapshot()
		needsRestart := (body.Enabled && !clSnap.TLSActive) || (body.Enabled != prevEnabled && body.Enabled) || (rPort != prevPort && clSnap.TLSActive)
		s.engine.Log("info", "Pengaturan Akses Remote diperbarui: Aktif=%v, Port=%d.", body.Enabled, rPort)
		res := s.authStatusPayload(r)
		res["ok"] = true
		res["needsRestart"] = needsRestart
		writeJSON(w, 200, res)
	})

	// Vault Security Routes (always accessible so user can setup/unlock)
	s.mux.HandleFunc("/api/vault/status", func(w http.ResponseWriter, r *http.Request) {
		s.vault.CheckAutoLock()
		writeJSON(w, 200, map[string]any{"ok": true, "security": s.vault.SecurityStatus()})
	})

	s.mux.HandleFunc("/api/vault/setup", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Passcode string `json:"passcode"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		migrated, err := s.vault.SetupPasscode(body.Passcode)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "migrated": migrated, "security": s.vault.SecurityStatus()})
	})

	s.mux.HandleFunc("/api/vault/unlock", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Passcode string `json:"passcode"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.vault.Unlock(body.Passcode); err != nil {
			writeJSON(w, 401, map[string]any{"ok": false, "error": err.Error(), "security": s.vault.SecurityStatus()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "security": s.vault.SecurityStatus()})
	})

	s.mux.HandleFunc("/api/vault/lock", func(w http.ResponseWriter, r *http.Request) {
		s.vault.Lock()
		s.engine.Log("info", "Brankas dikunci oleh pengguna.")
		writeJSON(w, 200, map[string]any{"ok": true, "security": s.vault.SecurityStatus()})
	})

	s.mux.HandleFunc("/api/vault/change-passcode", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			OldPasscode string `json:"oldPasscode"`
			NewPasscode string `json:"newPasscode"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.vault.ChangePasscode(body.OldPasscode, body.NewPasscode); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "security": s.vault.SecurityStatus()})
	})

	s.mux.HandleFunc("/api/vault/autolock", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Minutes int `json:"minutes"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if body.Minutes < 0 {
			body.Minutes = 0
		}
		_ = s.store.Update(func(c *config.Config) {
			c.AutoLockMinutes = body.Minutes
		})
		writeJSON(w, 200, map[string]any{"ok": true, "security": s.vault.SecurityStatus()})
	})

	s.mux.HandleFunc("/api/vault/autorejoin", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		_ = s.store.Update(func(c *config.Config) {
			c.AutoRejoinEnabled = body.Enabled
		})
		if body.Enabled {
			s.engine.Log("info", "Auto-Rejoin Watchdog diaktifkan (rejoin otomatis jika akun disconnect >20 dtk).")
		} else {
			s.engine.Log("info", "Auto-Rejoin Watchdog dimatikan.")
		}
		writeJSON(w, 200, map[string]any{"ok": true, "security": s.vault.SecurityStatus(), "config": s.store.Get()})
	})

	s.mux.HandleFunc("/api/vault/open-folder", func(w http.ResponseWriter, r *http.Request) {
		if err := winapi.OpenFolderInExplorer(s.appDir); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "dir": s.appDir})
	})

	s.mux.HandleFunc("/api/vault/migrate-portable", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		exe, err := os.Executable()
		if err != nil {
			writeErr(w, 500, "gagal mendeteksi folder executable: "+err.Error())
			return
		}
		targetDir, err := s.vault.MigrateToPortable(filepath.Dir(exe))
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":        true,
			"targetDir": targetDir,
			"message":   "Data brankas & konfigurasi sudah disalin ke folder portable .\\data\\. Restart aplikasi untuk menggunakannya secara penuh.",
		})
	})

	s.mux.HandleFunc("/api/vault/backup", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		raw, err := s.vault.ReadEncryptedBackup()
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="hlmanager-vault-backup.enc.json"`)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		_, _ = w.Write(raw)
	})

	s.mux.HandleFunc("/api/vault/restore", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, 16*1024*1024))
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		// Support either wrapped {"envelopeJson": "..."} or raw vault.enc.json body
		var wrapped struct {
			EnvelopeJSON string `json:"envelopeJson"`
		}
		payload := bytes.TrimSpace(raw)
		if json.Unmarshal(payload, &wrapped) == nil && strings.TrimSpace(wrapped.EnvelopeJSON) != "" {
			payload = []byte(wrapped.EnvelopeJSON)
		}
		if err := s.vault.RestoreEncryptedBackup(payload); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "security": s.vault.SecurityStatus()})
	})

	s.mux.HandleFunc("/api/vault/backups", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":        true,
			"backupDir": s.vault.BackupDir(),
			"backups":   s.vault.ListRollingBackups(),
		})
	})

	s.mux.HandleFunc("/api/vault/backups/create", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		name, err := s.vault.CreateRollingBackup("manual")
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		s.engine.Log("info", "Snapshot backup terenkripsi dibuat: %s", name)
		writeJSON(w, 200, map[string]any{"ok": true, "name": name, "backups": s.vault.ListRollingBackups()})
	})

	s.mux.HandleFunc("/api/vault/backups/restore", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.vault.RestoreRollingBackup(body.Name); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "security": s.vault.SecurityStatus()})
	})

	// Status & Telemetry
	s.mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		s.vault.CheckAutoLock()
		sec := s.vault.SecurityStatus()
		isLocal := isLoopbackRemote(r.RemoteAddr)
		var accViews []accounts.AccountView
		var accCounts accounts.SummaryCounts
		var groupSummaries []accounts.GroupSummary
		if sec.Unlocked {
			accViews, accCounts = s.vault.ListWithLiveState()
			groupSummaries = s.vault.ComputeGroupSummaries(accViews)
		} else {
			accViews = []accounts.AccountView{}
			groupSummaries = []accounts.GroupSummary{}
		}
		tFolder, tHits, tLast := s.tele.FolderStatus()
		writeJSON(w, 200, map[string]any{
			"ok":            true,
			"appVersion":    instance.AppVersion,
			"isLocal":       isLocal,
			"remoteAuth":    s.authStatusPayload(r),
			"security":      sec,
			"system":        s.engine.Snapshot(),
			"config":        sanitizedConfig(s.store.Get(), isLocal),
			"mutex":         s.holder.Status(),
			"graphics":      s.engine.GetGraphicsStatus(s.appDir),
			"accounts":      accViews,
			"accountCounts": accCounts,
			"groups":        groupSummaries,
			"cluster":       s.cluster.Snapshot(),
			"backups":       s.vault.ListRollingBackups(),
			"backupDir":     s.vault.BackupDir(),
			"directWave":    s.vault.GetWaveStatus(),
			"cookieCheck":   s.vault.GetCheckStatus(),
			"telemetry": map[string]any{
				"folder":    tFolder,
				"hits":      tHits,
				"lastScan":  tLast,
				"rateLimit": s.tele.RateLimitStatus(),
			},
			"wave": s.bridge.GetWaveStatus(),
			"logs": s.engine.GetLogs(),
		})
	})

	// Horse-Manager-Style Live Telemetry API (POST single object or JSON array)
	s.mux.HandleFunc("/api/telemetry", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			writeErr(w, 400, "empty body")
			return
		}
		if trimmed[0] == '[' {
			var list []telemetry.IngestPayload
			if err := json.Unmarshal(trimmed, &list); err != nil {
				writeErr(w, 400, err.Error())
				return
			}
			for _, p := range list {
				if p.Username != "" || p.UserID > 0 {
					s.tele.Ingest(p, "api")
				}
			}
			writeJSON(w, 200, map[string]any{"ok": true, "count": len(list)})
			return
		}
		var p telemetry.IngestPayload
		if err := json.Unmarshal(trimmed, &p); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if p.Username == "" && p.UserID == 0 {
			writeErr(w, 400, "username atau userId wajib diisi")
			return
		}
		out := s.tele.Ingest(p, "api")
		if s.store.Get().AutoRender3DOff && !out.Render3DDisabled && p.Username != "" {
			s.tele.MaybeAutoRenderOff(p.Username, out.Render3DDisabled)
		}
		cmds := s.tele.DrainLuaCommands(p.Username)
		writeJSON(w, 200, map[string]any{"ok": true, "telemetry": out, "commands": cmds})
	})

	s.mux.HandleFunc("/api/telemetry/lua-command", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Usernames []string `json:"usernames"`
			Action    string   `json:"action"`
			PlaceID   string   `json:"placeId"`
			JobID     string   `json:"jobId"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		targets := body.Usernames
		if len(targets) == 0 {
			views, _ := s.vault.ListWithLiveState()
			for _, av := range views {
				if av.Status == "running" && av.Username != "" {
					targets = append(targets, av.Username)
				}
			}
		}
		queued := 0
		for _, u := range targets {
			if s.tele.EnqueueLuaCommand(u, telemetry.LuaCommand{
				Action:  body.Action,
				PlaceID: body.PlaceID,
				JobID:   body.JobID,
			}) {
				queued++
			}
		}
		if queued == 0 {
			writeErr(w, 400, "Tidak ada akun aktif atau aksi Lua tidak valid (render_off / render_on / server_hop / rejoin_same).")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "queued": queued, "action": body.Action})
	})

	s.mux.HandleFunc("/api/telemetry/scan-folder", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Folder string `json:"folder"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		_ = s.store.Update(func(c *config.Config) {
			c.TelemetryFolder = strings.TrimSpace(body.Folder)
		})
		hits := 0
		if strings.TrimSpace(body.Folder) != "" {
			hits = s.tele.ScanFolder(body.Folder)
			s.engine.Log("info", "Telemetry Folder Watcher disetel ke %s (%d entri terbaca).", body.Folder, hits)
		} else {
			s.engine.Log("info", "Telemetry Folder Watcher dimatikan.")
		}
		writeJSON(w, 200, map[string]any{"ok": true, "hits": hits})
	})

	s.mux.HandleFunc("/api/telemetry/reset", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Username string `json:"username"`
		}
		_ = decodeJSON(r, &body)
		s.tele.ResetSession(body.Username)
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/telemetry/script.lua", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) {
			writeErr(w, 403, "loopback only")
			return
		}
		cfg := s.store.Get()
		lua := telemetry.GenerateAutoExecLua(cfg.Port, cfg.TelemetryProfile, cfg.TelemetryCurrencyKey)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(lua))
	})

	s.mux.HandleFunc("/api/telemetry/profile", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Profile         string `json:"profile"`
			CurrencyKey     string `json:"currencyKey"`
			AutoRender3DOff *bool  `json:"autoRender3dOff,omitempty"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		prof := strings.ToLower(strings.TrimSpace(body.Profile))
		if prof != "raycity" && prof != "universal" {
			prof = "auto"
		}
		ckey := strings.TrimSpace(body.CurrencyKey)
		var autoOff bool
		_ = s.store.Update(func(c *config.Config) {
			c.TelemetryProfile = prof
			c.TelemetryCurrencyKey = ckey
			if body.AutoRender3DOff != nil {
				c.AutoRender3DOff = *body.AutoRender3DOff
			}
			autoOff = c.AutoRender3DOff
		})
		s.engine.Log("info", "Profil Telemetri Game disetel ke %q (custom stat=%q, auto3dOff=%v).", prof, ckey, autoOff)
		writeJSON(w, 200, map[string]any{"ok": true, "profile": prof, "currencyKey": ckey, "autoRender3dOff": autoOff})
	})

	s.mux.HandleFunc("/api/telemetry/install-autoexec", func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) {
			writeErr(w, 403, "hanya tersedia dari PC lokal")
			return
		}
		var body struct {
			Folder string `json:"folder"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		cfg := s.store.Get()
		target, err := telemetry.InstallAutoExecLoader(body.Folder, cfg.Port)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		s.engine.Log("info", "Loader Telemetri AutoExec berhasil dipasang di %s.", target)
		writeJSON(w, 200, map[string]any{"ok": true, "path": target})
	})

	// Direct Cookie Account Vault Routes (all guarded by requireUnlocked)
	s.mux.HandleFunc("/api/accounts/import", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Cookies string `json:"cookies"`
			Note    string `json:"note"`
			Group   string `json:"group"`
			Verify  bool   `json:"verify"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		res := s.vault.ImportCookies(body.Cookies, body.Note, body.Group, body.Verify)
		writeJSON(w, 200, map[string]any{"ok": true, "result": res})
	})

	s.mux.HandleFunc("/api/accounts/bulk-search", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Usernames string `json:"usernames"`
			Mode      string `json:"mode"` // "exact" or "contains"
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		res := s.vault.BulkSearchUsernames(body.Usernames, body.Mode)
		writeJSON(w, 200, map[string]any{"ok": true, "result": res})
	})

	s.mux.HandleFunc("/api/accounts/assign-group", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			IDs   []string `json:"ids"`
			Group string   `json:"group"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		n := s.vault.AssignAccountsGroup(body.IDs, body.Group)
		writeJSON(w, 200, map[string]any{"ok": true, "updated": n})
	})

	s.mux.HandleFunc("/api/groups/save", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			Color          string `json:"color"`
			DefaultPlaceID string `json:"defaultPlaceId"`
			DefaultJobID   string `json:"defaultJobId"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		rec, err := s.vault.CreateOrUpdateGroup(body.ID, body.Name, body.Color, body.DefaultPlaceID, body.DefaultJobID)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "group": rec})
	})

	s.mux.HandleFunc("/api/groups/delete", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.vault.DeleteGroup(body.ID); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/accounts/remove", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			IDs []string `json:"ids"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		n := s.vault.RemoveIDs(body.IDs)
		writeJSON(w, 200, map[string]any{"ok": true, "removed": n})
	})

	s.mux.HandleFunc("/api/accounts/note", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			ID   string `json:"id"`
			Note string `json:"note"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.vault.UpdateNote(body.ID, body.Note); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/accounts/note-bulk", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			IDs  []string `json:"ids"`
			Note string   `json:"note"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		n := s.vault.UpdateNotesBulk(body.IDs, body.Note)
		writeJSON(w, 200, map[string]any{"ok": true, "updated": n})
	})

	s.mux.HandleFunc("/api/accounts/replace-cookie", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			ID     string `json:"id"`
			Cookie string `json:"cookie"`
			Verify bool   `json:"verify"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.vault.ReplaceCookie(body.ID, body.Cookie, body.Verify); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/accounts/remove-dead", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		n := s.vault.RemoveDeadCookies()
		writeJSON(w, 200, map[string]any{"ok": true, "removed": n})
	})

	s.mux.HandleFunc("/api/accounts/remove-duplicates", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		n := s.vault.RemoveDuplicateAccounts()
		writeJSON(w, 200, map[string]any{"ok": true, "removed": n})
	})

	s.mux.HandleFunc("/api/accounts/check", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			IDs []string `json:"ids"`
		}
		_ = decodeJSON(r, &body)
		if len(body.IDs) > 0 {
			s.vault.CheckIDs(body.IDs)
			s.tele.TriggerPresenceNow()
			writeJSON(w, 200, map[string]any{"ok": true, "count": len(body.IDs)})
			return
		}
		n := s.vault.CheckAll()
		s.tele.TriggerPresenceNow()
		writeJSON(w, 200, map[string]any{"ok": true, "count": n})
	})

	s.mux.HandleFunc("/api/accounts/export", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			IDs       []string `json:"ids"`
			OnlyValid bool     `json:"onlyValid"`
			Passcode  string   `json:"passcode"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.vault.VerifyPasscode(body.Passcode); err != nil {
			writeErr(w, 403, "Konfirmasi kode enkripsi salah: "+err.Error())
			return
		}
		text, n := s.vault.ExportCookies(body.IDs, body.OnlyValid)
		writeJSON(w, 200, map[string]any{"ok": true, "count": n, "cookies": text})
	})

	s.mux.HandleFunc("/api/accounts/launch", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var req accounts.DirectWaveRequest
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.vault.StartDirectWave(req); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "wave": s.vault.GetWaveStatus()})
	})

	s.mux.HandleFunc("/api/accounts/launch-cancel", func(w http.ResponseWriter, r *http.Request) {
		s.vault.CancelWave()
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/accounts/close-stuck", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		closed, names := s.vault.CloseStuckOrBanned()
		writeJSON(w, 200, map[string]any{"ok": true, "closed": closed, "names": names})
	})

	s.mux.HandleFunc("/api/accounts/roblox-log", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		accID := strings.TrimSpace(r.URL.Query().Get("id"))
		pidVal, _ := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("pid")), 10, 32)
		var username string
		var userID int64
		var boundPID uint32
		if accID != "" {
			username, userID, boundPID = s.vault.LookupAccountRuntime(accID)
		}
		if pidVal == 0 {
			pidVal = uint64(boundPID)
		}
		fileName, lines := s.tele.GetRawLogTail(username, userID, uint32(pidVal), 60)
		writeJSON(w, 200, map[string]any{
			"ok":       true,
			"username": username,
			"pid":      uint32(pidVal),
			"file":     fileName,
			"lines":    lines,
		})
	})

	// Config
	s.mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		isLocal := isLoopbackRemote(r.RemoteAddr)
		if r.Method == http.MethodGet {
			writeJSON(w, 200, map[string]any{"ok": true, "config": sanitizedConfig(s.store.Get(), isLocal)})
			return
		}
		if r.Method != http.MethodPost {
			writeErr(w, 405, "method not allowed")
			return
		}
		var incoming config.Config
		if err := decodeJSON(r, &incoming); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		cur := s.store.Get()
		if incoming.Port == 0 {
			incoming.Port = cur.Port
		}
		if incoming.RemotePort == 0 {
			incoming.RemotePort = cur.RemotePort
		}
		if incoming.RAMPort == 0 {
			incoming.RAMPort = 7963
		}
		if incoming.RAMHost == "" {
			incoming.RAMHost = "127.0.0.1"
		}
		// Always preserve sensitive/auth fields managed via dedicated endpoints
		incoming.RemoteAccessEnabled = cur.RemoteAccessEnabled
		incoming.RemotePassHash = cur.RemotePassHash
		incoming.RemotePassSalt = cur.RemotePassSalt
		if incoming.ClusterSecret == "" {
			incoming.ClusterSecret = cur.ClusterSecret
		}
		if incoming.UpdateGitHubToken == "" {
			incoming.UpdateGitHubToken = cur.UpdateGitHubToken
		}
		if incoming.TelegramBotToken == "" {
			incoming.TelegramBotToken = cur.TelegramBotToken
		}
		if incoming.DiscordWebhookURL == "" {
			incoming.DiscordWebhookURL = cur.DiscordWebhookURL
		}
		if incoming.UpdateChannel == "" {
			incoming.UpdateChannel = cur.UpdateChannel
		}
		if incoming.RobloxMutexName == "" {
			incoming.RobloxMutexName = cur.RobloxMutexName
		}
		if incoming.ExecutorCompanionMode {
			incoming.HoldMutexOnStartup = false
			incoming.AutoRejoinEnabled = false
		}
		if err := s.store.Set(incoming); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if incoming.ExecutorCompanionMode && s.holder != nil && s.holder.Status().Active {
			s.holder.Disable()
			s.engine.Log("info", "Mode Executor Companion (Volt-Safe) diaktifkan — Mutex dilepas & Auto-Rejoin dimatikan agar bebas bentrok dengan Volt.")
		}
		if incoming.AutoStartWindows != cur.AutoStartWindows {
			exePath, _ := os.Executable()
			if err := winapi.SetWindowsAutoStart("HLMANAGER", exePath, incoming.AutoStartWindows); err != nil {
				s.engine.Log("warn", "Auto-Start Windows gagal diubah: %v", err)
			} else {
				s.engine.Log("info", "Auto-Start saat Windows nyala: %v.", incoming.AutoStartWindows)
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true, "config": sanitizedConfig(s.store.Get(), isLocal)})
	})

	// Optimizer Presets & Actions
	s.mux.HandleFunc("/api/optimizer/preset", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name            string `json:"name"`
			ApplyNow        bool   `json:"applyNow"`
			UpdateGlobalXML bool   `json:"updateGlobalXml"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		ok := false
		_ = s.store.Update(func(c *config.Config) {
			ok = config.ApplyPreset(c, body.Name)
		})
		if !ok {
			writeErr(w, 400, "preset tidak dikenal: "+body.Name)
			return
		}
		cfg := s.store.Get()
		applied := 0
		if body.ApplyNow {
			applied, _ = s.engine.ApplyAll()
		}
		var xmlErr string
		if body.UpdateGlobalXML {
			if err := s.engine.ApplyGlobalGraphicsSettings(s.appDir, cfg.FpsCap, cfg.GraphicsQuality, cfg.WasapiMuteEnabled, cfg.GraphicsAPI); err != nil {
				xmlErr = err.Error()
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true, "config": cfg, "appliedClients": applied, "xmlWarning": xmlErr})
	})

	s.mux.HandleFunc("/api/optimizer/apply", func(w http.ResponseWriter, r *http.Request) {
		n, err := s.engine.ApplyAll()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "count": n})
	})

	s.mux.HandleFunc("/api/optimizer/restore", func(w http.ResponseWriter, r *http.Request) {
		n := s.engine.RestoreAllProcesses()
		writeJSON(w, 200, map[string]any{"ok": true, "count": n})
	})

	s.mux.HandleFunc("/api/optimizer/trim-ram", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PID uint32 `json:"pid"`
		}
		_ = decodeJSON(r, &body)
		if body.PID != 0 {
			if err := s.engine.TrimPID(body.PID); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
		n, saved := s.engine.TrimAllRAM()
		writeJSON(w, 200, map[string]any{"ok": true, "count": n, "savedMB": saved})
	})

	s.mux.HandleFunc("/api/system/clean-cache", func(w http.ResponseWriter, r *http.Request) {
		rep := s.engine.CleanRobloxCache()
		writeJSON(w, 200, map[string]any{"ok": true, "report": rep})
	})

	s.mux.HandleFunc("/api/optimizer/kernel-sweep", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PurgeStandby bool `json:"purgeStandby"`
		}
		body.PurgeStandby = true
		_ = decodeJSON(r, &body)
		combMB, sbOK, err := s.engine.KernelRamSweep(body.PurgeStandby)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "combinedMB": combMB, "standbyPurged": sbOK})
	})

	s.mux.HandleFunc("/api/optimizer/cool-mode", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enable    bool   `json:"enable"`
			MaxCpuPct uint32 `json:"maxCpuPct"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.engine.SetCoolMode(body.Enable, body.MaxCpuPct); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/optimizer/wasapi-mute", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Mute bool `json:"mute"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		n, err := s.engine.SetAudioMuteAll(body.Mute)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "sessions": n})
	})

	// Windows Manager
	s.mux.HandleFunc("/api/windows/arrange", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Mode string `json:"mode"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		n, err := s.engine.ArrangeWindows(body.Mode)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "count": n})
	})

	s.mux.HandleFunc("/api/windows/ghost", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enable bool `json:"enable"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		n := s.engine.SetGhostMode(body.Enable)
		writeJSON(w, 200, map[string]any{"ok": true, "count": n})
	})

	s.mux.HandleFunc("/api/windows/focus", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PID uint32 `json:"pid"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.engine.FocusPID(body.PID); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/windows/rename", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PID   uint32 `json:"pid"`
			Title string `json:"title"`
			All   bool   `json:"all"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if body.All {
			n := s.engine.AutoRenameAllWindows()
			writeJSON(w, 200, map[string]any{"ok": true, "count": n})
			return
		}
		if err := s.engine.RenamePIDWindow(body.PID, body.Title); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/windows/close", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PID uint32 `json:"pid"`
			All bool   `json:"all"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if body.All {
			s.vault.MarkAllManuallyClosed()
			n := s.engine.CloseAllRoblox()
			s.tele.TriggerPresenceNow()
			writeJSON(w, 200, map[string]any{"ok": true, "count": n})
			return
		}
		s.vault.MarkManuallyClosed(body.PID)
		if err := s.engine.ClosePID(body.PID); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		s.tele.TriggerPresenceNow()
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	// Graphics, Textures, Dual-GPU, Cache, Pagefile
	s.mux.HandleFunc("/api/graphics/global", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Restore      bool   `json:"restore"`
			FpsCap       int    `json:"fpsCap"`
			QualityLevel int    `json:"qualityLevel"`
			MuteVolume   bool   `json:"muteVolume"`
			GraphicsAPI  string `json:"graphicsApi"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if body.Restore {
			if err := s.engine.RestoreGlobalGraphicsSettings(s.appDir); err != nil {
				writeErr(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
		if err := s.engine.ApplyGlobalGraphicsSettings(s.appDir, body.FpsCap, body.QualityLevel, body.MuteVolume, body.GraphicsAPI); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		_ = s.store.Update(func(c *config.Config) {
			c.FpsCap = body.FpsCap
			c.GraphicsQuality = body.QualityLevel
			c.GraphicsAPI = body.GraphicsAPI
		})
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	s.mux.HandleFunc("/api/graphics/smooth-plastic", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enable bool `json:"enable"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		n, err := s.engine.ToggleSmoothPlastic(s.appDir, body.Enable)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "moved": n})
	})

	s.mux.HandleFunc("/api/graphics/gpu-preference", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Mode string `json:"mode"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		n, err := s.engine.SetDualGPUPreference(body.Mode)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "updated": n})
	})

	s.mux.HandleFunc("/api/graphics/sweep-cache", func(w http.ResponseWriter, r *http.Request) {
		mb, count := s.engine.SweepRobloxCache()
		writeJSON(w, 200, map[string]any{"ok": true, "freedMB": mb, "deleted": count})
	})

	s.mux.HandleFunc("/api/system/pagefile", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Restore bool   `json:"restore"`
			Drive   string `json:"drive"`
			SizeGB  int    `json:"sizeGB"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if body.Restore {
			if err := s.engine.RestorePagefile(s.appDir); err != nil {
				writeErr(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
		if err := s.engine.SetPagefileSizeGB(s.appDir, body.Drive, body.SizeGB); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	// Multi-Instance Mutex
	s.mux.HandleFunc("/api/mutex/enable", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.holder.EnableWithName(s.store.Get().RobloxMutexName)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		s.engine.Log("info", "Multi-Instance Mutex diaktifkan (%s, EventOwned=%v, Conflict=%v).", st.EventName, st.EventOwned, st.Conflict)
		writeJSON(w, 200, map[string]any{"ok": true, "mutex": st})
	})

	s.mux.HandleFunc("/api/mutex/disable", func(w http.ResponseWriter, r *http.Request) {
		st := s.holder.Disable()
		s.engine.Log("info", "Multi-Instance Mutex dimatikan.")
		writeJSON(w, 200, map[string]any{"ok": true, "mutex": st})
	})

	// RAM 3.7.2 Bridge
	s.mux.HandleFunc("/api/ram/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"ok":   true,
			"ram":  s.bridge.CheckStatus(),
			"wave": s.bridge.GetWaveStatus(),
		})
	})

	s.mux.HandleFunc("/api/ram/enable-ini", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Folder string `json:"folder"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		iniPath, err := s.bridge.EnableRAMWebServerInIni(body.Folder)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "iniPath": iniPath})
	})

	s.mux.HandleFunc("/api/ram/wave-launch", func(w http.ResponseWriter, r *http.Request) {
		var req rambridge.WaveRequest
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.bridge.StartWaveLaunch(req); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "wave": s.bridge.GetWaveStatus()})
	})

	s.mux.HandleFunc("/api/ram/wave-cancel", func(w http.ResponseWriter, r *http.Request) {
		s.bridge.CancelWave()
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	// Multi-VPS / Multi-PC Cluster Sync (Zero-Cookie Network + HMAC-SHA256 Anti-Replay)
	s.mux.HandleFunc("/api/cluster/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		if s.store.Get().ClusterMode != "hub" {
			writeJSON(w, http.StatusForbidden, cluster.HeartbeatResponse{OK: false, Error: "mesin ini tidak sedang dalam mode Master Hub"})
			return
		}
		defer r.Body.Close()
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
		if err != nil {
			writeJSON(w, 400, cluster.HeartbeatResponse{OK: false, Error: err.Error()})
			return
		}
		legacy, authErr := s.cluster.ValidateHeartbeatRequest(
			r.Header.Get("Authorization"),
			r.Header.Get(cluster.HeaderTimestamp),
			r.Header.Get(cluster.HeaderNonce),
			r.Header.Get(cluster.HeaderSignature),
			rawBody,
		)
		if authErr != nil {
			writeJSON(w, http.StatusUnauthorized, cluster.HeartbeatResponse{OK: false, Error: authErr.Error()})
			return
		}
		var payload cluster.HeartbeatPayload
		if err := json.Unmarshal(rawBody, &payload); err != nil {
			writeJSON(w, 400, cluster.HeartbeatResponse{OK: false, Error: err.Error()})
			return
		}
		res := s.cluster.HandleHeartbeatWithMeta(payload, r.RemoteAddr, legacy)
		writeJSON(w, 200, res)
	})

	s.mux.HandleFunc("/api/cluster/config", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Mode           string `json:"mode"` // "standalone", "hub", "worker"
			NodeName       string `json:"nodeName"`
			HubURL         string `json:"hubUrl"`
			FallbackHubURL string `json:"fallbackHubUrl"`
			HubCertSHA256  string `json:"hubCertSha256"`
			BindAddr       string `json:"bindAddr"` // "127.0.0.1" or "0.0.0.0"
			RemotePort     int    `json:"remotePort"`
			TLSEnabled     *bool  `json:"tlsEnabled"`
			StrictHMAC     *bool  `json:"strictHmac"`
			Secret         string `json:"secret"`
			GenerateSecret bool   `json:"generateSecret"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		mode := strings.ToLower(strings.TrimSpace(body.Mode))
		if mode != "hub" && mode != "worker" {
			mode = "standalone"
		}
		bindAddr := strings.TrimSpace(body.BindAddr)
		if bindAddr != "0.0.0.0" {
			bindAddr = "127.0.0.1"
		}
		prev := s.store.Get()

		validateHubURL := func(label, raw string) error {
			u := strings.TrimSpace(raw)
			if u == "" {
				return nil
			}
			if strings.HasPrefix(u, "hlm_") {
				return fmt.Errorf("%s berisi Cluster Secret Token (hlm_...) — tempel token ke kotak Cluster Secret Token, bukan kotak URL", label)
			}
			lower := strings.ToLower(u)
			if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
				return fmt.Errorf("%s wajib diawali http:// atau https:// (contoh: https://...run.app)", label)
			}
			return nil
		}
		if err := validateHubURL("URL Hub Utama", body.HubURL); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := validateHubURL("URL Hub Cadangan", body.FallbackHubURL); err != nil {
			writeErr(w, 400, err.Error())
			return
		}

		var finalSecret string
		_ = s.store.Update(func(c *config.Config) {
			c.ClusterMode = mode
			if strings.TrimSpace(body.NodeName) != "" {
				c.ClusterNodeName = strings.TrimSpace(body.NodeName)
			}
			c.ClusterHubURL = strings.TrimRight(strings.TrimSpace(body.HubURL), "/")
			c.ClusterFallbackHubURL = strings.TrimRight(strings.TrimSpace(body.FallbackHubURL), "/")
			c.ClusterHubCertSHA256 = cluster.NormalizeFingerprint(body.HubCertSHA256)
			c.ClusterBindAddr = bindAddr
			if body.RemotePort > 0 {
				c.RemotePort = body.RemotePort
			}
			if body.TLSEnabled != nil {
				c.ClusterTLSEnabled = *body.TLSEnabled
			}
			if body.StrictHMAC != nil {
				c.ClusterStrictHMAC = *body.StrictHMAC
			}
			if body.GenerateSecret {
				c.ClusterSecret = cluster.GenerateSecret()
			} else if strings.TrimSpace(body.Secret) != "" {
				c.ClusterSecret = strings.TrimSpace(body.Secret)
			} else if mode == "hub" && strings.TrimSpace(c.ClusterSecret) == "" {
				c.ClusterSecret = cluster.GenerateSecret()
			}
			finalSecret = c.ClusterSecret
		})
		cur := s.store.Get()
		needsRestart := (mode == "hub" && (prev.ClusterMode != "hub" || prev.ClusterBindAddr != cur.ClusterBindAddr || prev.ClusterTLSEnabled != cur.ClusterTLSEnabled || prev.RemotePort != cur.RemotePort))
		s.engine.Log("info", "Pengaturan Multi-VPS Cluster diperbarui: Mode=%s, Node=%s, Bind=%s, TLS=%v, StrictHMAC=%v.", mode, cur.ClusterNodeName, bindAddr, cur.ClusterTLSEnabled, cur.ClusterStrictHMAC)
		writeJSON(w, 200, map[string]any{
			"ok":           true,
			"cluster":      s.cluster.Snapshot(),
			"secret":       finalSecret,
			"needsRestart": needsRestart,
		})
	})

	s.mux.HandleFunc("/api/cluster/test", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		if err := s.cluster.TestWorkerConnection(); err != nil {
			writeErr(w, 400, "Koneksi ke Hub gagal: "+err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "cluster": s.cluster.Snapshot()})
	})

	s.mux.HandleFunc("/api/cluster/command", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			NodeName    string   `json:"nodeName"`
			Action      string   `json:"action"`
			AccountIDs  []string `json:"accountIds"`
			PlaceID     string   `json:"placeId"`
			JobID       string   `json:"jobId"`
			PrivateCode string   `json:"privateCode"`
			Group       string   `json:"group"`
			Note        string   `json:"note"`
			PID         uint32   `json:"pid"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		err := s.cluster.QueueCommand(body.NodeName, cluster.RemoteCommand{
			Action:      body.Action,
			AccountIDs:  body.AccountIDs,
			PlaceID:     body.PlaceID,
			JobID:       body.JobID,
			PrivateCode: body.PrivateCode,
			Group:       body.Group,
			Note:        body.Note,
			PID:         body.PID,
		})
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "cluster": s.cluster.Snapshot()})
	})

	s.mux.HandleFunc("/api/cluster/remove-node", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			NodeName string `json:"nodeName"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		s.cluster.RemoveNode(body.NodeName)
		writeJSON(w, 200, map[string]any{"ok": true, "cluster": s.cluster.Snapshot()})
	})

	s.mux.HandleFunc("/api/cluster/sync-vault", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			NodeName string `json:"nodeName"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.cluster.QueueVaultSync(body.NodeName); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Brankas terenkripsi (AES-256-GCM ciphertext) dikirim ke VPS " + body.NodeName + "."})
	})

	// Zero-Knowledge E2E Vault Push via Cloud Hub (strictly localhost-only!)
	s.mux.HandleFunc("/api/cluster/push-vault", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			TargetNodeName string `json:"targetNodeName"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.cluster.PushEncryptedVaultToHub(body.TargetNodeName); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Ciphertext brankas AES-256-GCM berhasil dikirim via Cloud Hub ke VPS " + strings.TrimSpace(body.TargetNodeName) + " (akan diterapkan dalam ~4 dtk)."})
	})

	// Optional Webhook Notifier (Discord + Telegram Bot)
	s.mux.HandleFunc("/api/notify/config", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			DiscordWebhookURL   string `json:"discordWebhookUrl"`
			TelegramBotToken    string `json:"telegramBotToken"`
			TelegramChatID      string `json:"telegramChatId"`
			NotifyOnDeadCookie  bool   `json:"notifyOnDeadCookie"`
			NotifyOnDisconnect  bool   `json:"notifyOnDisconnect"`
			NotifyOnNodeOffline bool   `json:"notifyOnNodeOffline"`
			NotifyOnHighRam     bool   `json:"notifyOnHighRam"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		_ = s.store.Update(func(c *config.Config) {
			c.DiscordWebhookURL = strings.TrimSpace(body.DiscordWebhookURL)
			c.TelegramBotToken = strings.TrimSpace(body.TelegramBotToken)
			c.TelegramChatID = strings.TrimSpace(body.TelegramChatID)
			c.NotifyOnDeadCookie = body.NotifyOnDeadCookie
			c.NotifyOnDisconnect = body.NotifyOnDisconnect
			c.NotifyOnNodeOffline = body.NotifyOnNodeOffline
			c.NotifyOnHighRam = body.NotifyOnHighRam
		})
		writeJSON(w, 200, map[string]any{"ok": true, "config": s.store.Get()})
	})

	s.mux.HandleFunc("/api/notify/test", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			WebhookURL       string `json:"webhookUrl"`
			TelegramBotToken string `json:"telegramBotToken"`
			TelegramChatID   string `json:"telegramChatId"`
		}
		_ = decodeJSON(r, &body)
		if err := s.notifier.SendTest(body.WebhookURL, body.TelegramBotToken, body.TelegramChatID); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	// Single-Instance Ping, Compatibility Diagnostics, Seamless Handoff & In-App Updater
	s.mux.HandleFunc("/api/system/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, instance.PingResponse{
			OK:      true,
			App:     "HLMANAGER",
			Version: instance.AppVersion,
			PID:     os.Getpid(),
			URL:     s.localURL,
		})
	})

	s.mux.HandleFunc("/api/system/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.store.Get()
		sys := s.engine.Snapshot()
		cl := s.cluster.Snapshot()
		muxSt := s.holder.Status()
		rl := s.tele.RateLimitStatus()
		warnings := make([]string, 0)
		if !muxSt.Active {
			warnings = append(warnings, "Multi-Instance Mutex tidak aktif")
		} else if muxSt.Conflict {
			warnings = append(warnings, "Konflik Mutex terdeteksi (ada Roblox/launcher lain berjalan sebelum HLMANAGER)")
		}
		if rl.Limited {
			warnings = append(warnings, fmt.Sprintf("API Roblox Presence sedang rate-limited (cooldown %d dtk)", rl.RemainingSec))
		}
		if cfg.ClusterMode == "hub" && !cl.TLSActive {
			warnings = append(warnings, "Mode Hub berjalan tanpa HTTPS aktif (aktifkan TLS atau gunakan Tailscale/VPN)")
		}
		if cfg.ClusterMode == "hub" && !cfg.ClusterStrictHMAC {
			warnings = append(warnings, "Strict HMAC dimatikan (mode transisi Worker v2.8 aktif)")
		}
		writeJSON(w, 200, map[string]any{
			"ok":                  true,
			"appVersion":          instance.AppVersion,
			"isWindows":           sys.IsWindows,
			"isAdmin":             sys.IsAdmin,
			"mutex":               muxSt,
			"robloxClientCount":   sys.ClientCount,
			"robloxMutexName":     cfg.RobloxMutexName,
			"robloxWindowPrefixes": cfg.RobloxWindowPrefixes,
			"rateLimit":           rl,
			"logFile":             s.engine.LogFilePath(),
			"tlsActive":           cl.TLSActive,
			"tlsFingerprint":      cl.TLSFingerprint,
			"remotePort":          cl.RemotePort,
			"remoteAccessEnabled": cfg.RemoteAccessEnabled,
			"strictHmac":          cfg.ClusterStrictHMAC,
			"updateChannel":       cfg.UpdateChannel,
			"warnings":            warnings,
		})
	})

	s.mux.HandleFunc("/api/system/handoff", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		var body struct {
			Token      string `json:"token"`
			NewVersion string `json:"newVersion"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if s.handoffToken == "" || subtle.ConstantTimeCompare([]byte(body.Token), []byte(s.handoffToken)) != 1 {
			writeErr(w, 403, "handoff token tidak valid")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Menyerahkan port ke HLMANAGER v" + body.NewVersion})
		go func() {
			time.Sleep(150 * time.Millisecond)
			if s.onHandoff != nil {
				s.onHandoff()
			}
		}()
	})

	type ghReleaseAsset struct {
		Name               string `json:"name"`
		URL                string `json:"url"`
		BrowserDownloadURL string `json:"browser_download_url"`
	}
	type ghReleaseInfo struct {
		TagName    string           `json:"tag_name"`
		HTMLURL    string           `json:"html_url"`
		Name       string           `json:"name"`
		Draft      bool             `json:"draft"`
		Prerelease bool             `json:"prerelease"`
		Assets     []ghReleaseAsset `json:"assets"`
	}
	fetchLatestReleaseViaRedirect := func(repo string) (ghReleaseInfo, error) {
		var rel ghReleaseInfo
		webURL := fmt.Sprintf("https://github.com/%s/releases/latest", repo)
		req, err := http.NewRequest(http.MethodHead, webURL, nil)
		if err != nil {
			return rel, err
		}
		req.Header.Set("User-Agent", "HLMANAGER/"+instance.AppVersion)
		cli := &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		resp, err := cli.Do(req)
		if err != nil {
			return rel, err
		}
		defer resp.Body.Close()
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		if (resp.StatusCode < 300 || resp.StatusCode >= 400) || !strings.Contains(loc, "/releases/tag/") {
			return rel, fmt.Errorf("redirect rilis GitHub tidak tersedia (HTTP %d)", resp.StatusCode)
		}
		idx := strings.LastIndex(loc, "/releases/tag/")
		tag := strings.TrimSpace(loc[idx+len("/releases/tag/"):])
		if q := strings.IndexAny(tag, "?#/"); q >= 0 {
			tag = tag[:q]
		}
		if tag == "" {
			return rel, fmt.Errorf("tag rilis GitHub kosong")
		}
		dlBase := fmt.Sprintf("https://github.com/%s/releases/download/%s/", repo, tag)
		rel = ghReleaseInfo{
			TagName: tag,
			HTMLURL: fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, tag),
			Name:    "HLMANAGER " + tag,
			Assets: []ghReleaseAsset{
				{Name: "HLMANAGER.exe", BrowserDownloadURL: dlBase + "HLMANAGER.exe"},
				{Name: "HLMANAGER-console.exe", BrowserDownloadURL: dlBase + "HLMANAGER-console.exe"},
				{Name: "RoScale64.exe", BrowserDownloadURL: dlBase + "RoScale64.exe"},
				{Name: "SHA256SUMS.txt", BrowserDownloadURL: dlBase + "SHA256SUMS.txt"},
			},
		}
		return rel, nil
	}

	fetchLatestRelease := func(repo, tok, channel string) (ghReleaseInfo, error) {
		var rel ghReleaseInfo
		isBeta := strings.EqualFold(strings.TrimSpace(channel), "beta")

		// For public stable repos without a token, use github.com/releases/latest 302 redirect first:
		// zero GitHub REST API rate limit (works reliably on shared datacenter/VPS IPs).
		if !isBeta && tok == "" {
			if r, err := fetchLatestReleaseViaRedirect(repo); err == nil && r.TagName != "" {
				return r, nil
			}
		}

		apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
		if isBeta {
			apiURL = fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=10", repo)
		}
		req, err := http.NewRequest(http.MethodGet, apiURL, nil)
		if err != nil {
			return rel, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "HLMANAGER/"+instance.AppVersion)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		cli := &http.Client{Timeout: 10 * time.Second}
		resp, err := cli.Do(req)
		if err != nil {
			if !isBeta {
				if r, rerr := fetchLatestReleaseViaRedirect(repo); rerr == nil && r.TagName != "" {
					return r, nil
				}
			}
			return rel, fmt.Errorf("Gagal menghubungi GitHub Releases: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == 404 || resp.StatusCode == 401 {
			return rel, fmt.Errorf("Repo bersifat Private — isi GitHub Token (read-only) atau gunakan Update Offline dengan memilih file HLMANAGER.exe baru.")
		}
		if resp.StatusCode == 403 || resp.StatusCode == 429 {
			if !isBeta {
				if r, rerr := fetchLatestReleaseViaRedirect(repo); rerr == nil && r.TagName != "" {
					return r, nil
				}
			}
			return rel, fmt.Errorf("GitHub API rate limit di IP VPS ini (HTTP %d). Coba lagi beberapa menit atau isi GitHub Token read-only.", resp.StatusCode)
		}
		if resp.StatusCode != 200 {
			return rel, fmt.Errorf("GitHub Releases mengembalikan HTTP %d", resp.StatusCode)
		}
		if isBeta {
			var list []ghReleaseInfo
			if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
				return rel, fmt.Errorf("Respons rilis GitHub tidak valid")
			}
			for _, item := range list {
				if !item.Draft && item.TagName != "" {
					return item, nil
				}
			}
			return rel, fmt.Errorf("Belum ada rilis tersedia pada channel Beta")
		}
		if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil || rel.TagName == "" {
			return rel, fmt.Errorf("Respons rilis GitHub tidak valid")
		}
		return rel, nil
	}

	s.mux.HandleFunc("/api/system/check-update", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Repo    string `json:"repo"`
			Token   string `json:"token"`
			Channel string `json:"channel"`
		}
		_ = decodeJSON(r, &body)
		cfg := s.store.Get()
		repo := strings.TrimSpace(body.Repo)
		if repo == "" {
			repo = strings.TrimSpace(cfg.UpdateGitHubRepo)
		}
		if repo == "" {
			repo = "pernanplanc08/HLMANAGER"
		}
		tok := strings.TrimSpace(body.Token)
		if tok == "" {
			tok = strings.TrimSpace(cfg.UpdateGitHubToken)
		}
		channel := strings.ToLower(strings.TrimSpace(body.Channel))
		if channel != "beta" && channel != "stable" {
			channel = strings.ToLower(strings.TrimSpace(cfg.UpdateChannel))
		}
		if channel != "beta" {
			channel = "stable"
		}
		if body.Token != "" || body.Channel != "" {
			_ = s.store.Update(func(c *config.Config) {
				c.UpdateGitHubRepo = repo
				if body.Token != "" {
					c.UpdateGitHubToken = tok
				}
				c.UpdateChannel = channel
			})
		}

		rel, err := fetchLatestRelease(repo, tok, channel)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		hasExe := false
		hasSha := false
		for _, a := range rel.Assets {
			if strings.EqualFold(a.Name, "HLMANAGER.exe") || strings.EqualFold(a.Name, "RoScale64.exe") {
				hasExe = true
			}
			if strings.EqualFold(a.Name, "SHA256SUMS.txt") {
				hasSha = true
			}
		}
		updateAvail := instance.CompareVersion(rel.TagName, instance.AppVersion) > 0
		latestClean := strings.TrimPrefix(rel.TagName, "v")
		s.setUpdateInfo(UpdateInfo{
			Available:       updateAvail,
			CurrentVersion:  instance.AppVersion,
			LatestVersion:   latestClean,
			ReleaseURL:      rel.HTMLURL,
			ReleaseName:     rel.Name,
			Channel:         channel,
			CanAutoDownload: hasExe,
			HasSHA256:       hasSha,
			CheckedAt:       time.Now().Format(time.RFC3339),
		})
		writeJSON(w, 200, map[string]any{
			"ok":              true,
			"channel":         channel,
			"prerelease":      rel.Prerelease,
			"currentVersion":  instance.AppVersion,
			"latestVersion":   latestClean,
			"updateAvailable": updateAvail,
			"canAutoDownload": hasExe,
			"hasSha256":       hasSha,
			"releaseUrl":      rel.HTMLURL,
			"releaseName":     rel.Name,
		})
	})

	runGitHubSelfUpdate := func(repoOverride, tokOverride, channelOverride string, onlyIfNewer bool) (bool, string, error) {
		cfg := s.store.Get()
		repo := strings.TrimSpace(repoOverride)
		if repo == "" {
			repo = strings.TrimSpace(cfg.UpdateGitHubRepo)
		}
		if repo == "" {
			repo = "pernanplanc08/HLMANAGER"
		}
		tok := strings.TrimSpace(tokOverride)
		if tok == "" {
			tok = strings.TrimSpace(cfg.UpdateGitHubToken)
		}
		channel := strings.ToLower(strings.TrimSpace(channelOverride))
		if channel != "beta" && channel != "stable" {
			channel = strings.ToLower(strings.TrimSpace(cfg.UpdateChannel))
		}
		if channel != "beta" {
			channel = "stable"
		}
		rel, err := fetchLatestRelease(repo, tok, channel)
		if err != nil {
			return false, "", err
		}
		if onlyIfNewer && instance.CompareVersion(rel.TagName, instance.AppVersion) <= 0 {
			return false, fmt.Sprintf("Sudah versi terbaru (v%s).", instance.AppVersion), nil
		}
		curExePath, _ := os.Executable()
		wantConsole := strings.Contains(strings.ToLower(filepath.Base(curExePath)), "console")
		var exeAsset, shaAsset *ghReleaseAsset
		for i := range rel.Assets {
			name := rel.Assets[i].Name
			if wantConsole && strings.EqualFold(name, "HLMANAGER-console.exe") {
				exeAsset = &rel.Assets[i]
			} else if !wantConsole && strings.EqualFold(name, "HLMANAGER.exe") {
				exeAsset = &rel.Assets[i]
			} else if exeAsset == nil && (strings.EqualFold(name, "HLMANAGER.exe") || strings.EqualFold(name, "RoScale64.exe")) {
				exeAsset = &rel.Assets[i]
			}
			if strings.EqualFold(name, "SHA256SUMS.txt") {
				shaAsset = &rel.Assets[i]
			}
		}
		if exeAsset == nil {
			return false, "", fmt.Errorf("Asset HLMANAGER.exe tidak ditemukan pada rilis %s", rel.TagName)
		}

		downloadAsset := func(a *ghReleaseAsset, maxBytes int64) ([]byte, error) {
			// For public repos without a token, prefer direct browser_download_url (GitHub CDN, no API rate limit).
			dlURL := a.BrowserDownloadURL
			if tok != "" && a.URL != "" {
				dlURL = a.URL
			} else if dlURL == "" {
				dlURL = a.URL
			}
			req, err := http.NewRequest(http.MethodGet, dlURL, nil)
			if err != nil {
				return nil, err
			}
			if tok != "" && a.URL != "" && dlURL == a.URL {
				req.Header.Set("Accept", "application/octet-stream")
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			req.Header.Set("User-Agent", "HLMANAGER/"+instance.AppVersion)
			cli := &http.Client{Timeout: 60 * time.Second}
			resp, err := cli.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				return nil, fmt.Errorf("unduh %s gagal (HTTP %d)", a.Name, resp.StatusCode)
			}
			return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		}

		exeBytes, err := downloadAsset(exeAsset, 40*1024*1024)
		if err != nil {
			return false, "", err
		}
		if len(exeBytes) < 1024*64 || exeBytes[0] != 'M' || exeBytes[1] != 'Z' {
			return false, "", fmt.Errorf("file yang diunduh bukan executable Windows (.exe) yang valid")
		}
		shaVerified := false
		if shaAsset != nil {
			if sumBytes, serr := downloadAsset(shaAsset, 256*1024); serr == nil {
				expected := instance.ParseSHA256Sums(string(sumBytes), exeAsset.Name)
				if expected != "" {
					if verr := instance.VerifySHA256(exeBytes, expected); verr != nil {
						return false, "", verr
					}
					shaVerified = true
				}
			}
		}

		curExe, err := os.Executable()
		if err != nil {
			return false, "", err
		}
		_, _ = s.vault.CreateRollingBackup("before-online-update")
		newExe := filepath.Join(filepath.Dir(curExe), "HLMANAGER.new.exe")
		if err := os.WriteFile(newExe, exeBytes, 0o755); err != nil {
			return false, "", fmt.Errorf("gagal menyimpan binary update: %w", err)
		}
		if err := instance.LaunchSelfUpdateSwap(curExe, newExe); err != nil {
			return false, "", err
		}
		msg := fmt.Sprintf("Update %s berhasil diunduh (SHA-256=%v)! HLMANAGER restart otomatis dalam 2 dtk tanpa menutup Roblox.", rel.TagName, shaVerified)
		go func() {
			time.Sleep(400 * time.Millisecond)
			if s.onHandoff != nil {
				s.onHandoff()
			}
		}()
		return shaVerified, msg, nil
	}

	if s.cluster != nil {
		s.cluster.SetSelfUpdateFunc(func() (string, error) {
			_, msg, err := runGitHubSelfUpdate("", "", "", true)
			return msg, err
		})
	}

	// Background App-Style Update Checker (runs 8s after startup + every 6h)
	go func() {
		checkOnce := func() {
			cfg := s.store.Get()
			if !cfg.AutoCheckUpdate {
				return
			}
			repo := strings.TrimSpace(cfg.UpdateGitHubRepo)
			if repo == "" {
				repo = "pernanplanc08/HLMANAGER"
			}
			channel := strings.ToLower(strings.TrimSpace(cfg.UpdateChannel))
			if channel != "beta" {
				channel = "stable"
			}
			rel, err := fetchLatestRelease(repo, strings.TrimSpace(cfg.UpdateGitHubToken), channel)
			if err != nil || rel.TagName == "" {
				return
			}
			hasExe, hasSha := false, false
			for _, a := range rel.Assets {
				if strings.EqualFold(a.Name, "HLMANAGER.exe") || strings.EqualFold(a.Name, "RoScale64.exe") {
					hasExe = true
				}
				if strings.EqualFold(a.Name, "SHA256SUMS.txt") {
					hasSha = true
				}
			}
			avail := instance.CompareVersion(rel.TagName, instance.AppVersion) > 0
			latestClean := strings.TrimPrefix(rel.TagName, "v")
			info := UpdateInfo{
				Available:       avail,
				CurrentVersion:  instance.AppVersion,
				LatestVersion:   latestClean,
				ReleaseURL:      rel.HTMLURL,
				ReleaseName:     rel.Name,
				Channel:         channel,
				CanAutoDownload: hasExe,
				HasSHA256:       hasSha,
				CheckedAt:       time.Now().Format(time.RFC3339),
			}
			s.setUpdateInfo(info)
			if avail {
				if s.engine != nil {
					s.engine.Log("info", "[Auto-Update] Versi terbaru HLMANAGER v%s tersedia (sekarang v%s).", latestClean, instance.AppVersion)
				}
				winapi.ShowTrayNotification(
					"Update HLMANAGER v"+latestClean,
					"Versi terbaru tersedia! Buka HLMANAGER dan klik Update Sekarang (Roblox tidak ditutup).",
					false,
				)
			}
			if avail && hasExe && cfg.AutoApplyUpdate && winapi.IsWindows() && s.vault != nil && !s.vault.GetWaveStatus().Running {
				info.AutoApplying = true
				s.setUpdateInfo(info)
				if s.engine != nil {
					s.engine.Log("info", "[Auto-Update] Auto-Apply aktif — mengunduh & menerapkan HLMANAGER v%s otomatis...", latestClean)
				}
				if _, msg, uerr := runGitHubSelfUpdate("", "", "", true); uerr != nil {
					info.AutoApplying = false
					s.setUpdateInfo(info)
					if s.engine != nil {
						s.engine.Log("warn", "[Auto-Update] Gagal auto-apply v%s: %v", latestClean, uerr)
					}
				} else if s.engine != nil {
					s.engine.Log("info", "[Auto-Update] %s", msg)
				}
			}
		}

		time.Sleep(8 * time.Second)
		checkOnce()
		tk := time.NewTicker(6 * time.Hour)
		defer tk.Stop()
		for range tk.C {
			checkOnce()
		}
	}()

	s.mux.HandleFunc("/api/system/download-update", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Repo    string `json:"repo"`
			Token   string `json:"token"`
			Channel string `json:"channel"`
		}
		_ = decodeJSON(r, &body)
		shaVerified, msg, err := runGitHubSelfUpdate(body.Repo, body.Token, body.Channel, false)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "sha256Verified": shaVerified, "message": msg})
	})

	s.mux.HandleFunc("/api/system/apply-update", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		curExe, err := os.Executable()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, 40*1024*1024))
		if err != nil || len(raw) < 1024*64 {
			writeErr(w, 400, "file update .exe tidak valid atau terlalu kecil")
			return
		}
		// Verify PE header ("MZ") for Windows executables
		if raw[0] != 'M' || raw[1] != 'Z' {
			writeErr(w, 400, "file yang dipilih bukan executable Windows (.exe) yang valid")
			return
		}
		_, _ = s.vault.CreateRollingBackup("before-update")
		newExe := filepath.Join(filepath.Dir(curExe), "HLMANAGER.new.exe")
		if err := os.WriteFile(newExe, raw, 0o755); err != nil {
			writeErr(w, 500, "gagal menulis file update: "+err.Error())
			return
		}
		if err := instance.LaunchSelfUpdateSwap(curExe, newExe); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Update diterapkan! HLMANAGER akan restart otomatis dalam 2 detik tanpa menutup Roblox."})
		go func() {
			time.Sleep(400 * time.Millisecond)
			if s.onHandoff != nil {
				s.onHandoff()
			}
		}()
	})

	// Admin Relaunch & Shutdown
	s.mux.HandleFunc("/api/system/restart-admin", func(w http.ResponseWriter, r *http.Request) {
		if winapi.IsAdmin() {
			writeJSON(w, 200, map[string]any{"ok": true, "message": "Sudah berjalan sebagai Administrator"})
			return
		}
		portArg := "--port=" + strconv.Itoa(s.store.Get().Port) + " --no-open --replace"
		if err := winapi.RelaunchAsAdmin(portArg); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Memulai ulang sebagai Administrator..."})
		go func() {
			time.Sleep(400 * time.Millisecond)
			if s.onClose != nil {
				s.onClose()
			}
			os.Exit(0)
		}()
	})

	s.mux.HandleFunc("/api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if strings.ToUpper(r.Method) != "POST" {
			writeErr(w, 405, "POST only")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() {
			time.Sleep(250 * time.Millisecond)
			if s.onClose != nil {
				s.onClose()
			}
			os.Exit(0)
		}()
	})
}
