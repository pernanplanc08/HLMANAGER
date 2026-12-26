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
	mux          *http.ServeMux
	onClose      func()
	onHandoff    func()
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
		mux:          http.NewServeMux(),
		onClose:      onClose,
		onHandoff:    onHandoff,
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

// Handler enforces strict localhost-only isolation for the Dashboard and Vault APIs.
// When Hub mode binds 0.0.0.0, remote VPS Workers may ONLY reach POST /api/cluster/heartbeat
// (which requires a constant-time verified Bearer ClusterSecret).
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) {
			if r.URL.Path != "/api/cluster/heartbeat" {
				writeErr(w, http.StatusForbidden, "akses ditolak: Dashboard & Vault hanya dapat diakses dari localhost (127.0.0.1)")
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

func (s *Server) registerRoutes() {
	// Static Web UI
	sub, _ := fs.Sub(webFS, "web")
	fileServer := http.FileServer(http.FS(sub))
	s.mux.Handle("/", fileServer)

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
			"security":      sec,
			"system":        s.engine.Snapshot(),
			"config":        s.store.Get(),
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
				"folder":   tFolder,
				"hits":     tHits,
				"lastScan": tLast,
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
		writeJSON(w, 200, map[string]any{"ok": true, "telemetry": out})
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

	// Config
	s.mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, 200, map[string]any{"ok": true, "config": s.store.Get()})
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
		if incoming.RAMPort == 0 {
			incoming.RAMPort = 7963
		}
		if incoming.RAMHost == "" {
			incoming.RAMHost = "127.0.0.1"
		}
		if err := s.store.Set(incoming); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "config": s.store.Get()})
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
		st, err := s.holder.Enable()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		s.engine.Log("info", "Multi-Instance Mutex diaktifkan (EventOwned=%v, Conflict=%v).", st.EventOwned, st.Conflict)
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

	// Multi-VPS / Multi-PC Cluster Sync (Zero-Cookie Network)
	s.mux.HandleFunc("/api/cluster/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, 405, "POST only")
			return
		}
		if s.store.Get().ClusterMode != "hub" {
			writeJSON(w, http.StatusForbidden, cluster.HeartbeatResponse{OK: false, Error: "mesin ini tidak sedang dalam mode Master Hub"})
			return
		}
		if !s.cluster.ValidateAuth(r.Header.Get("Authorization")) {
			writeJSON(w, http.StatusUnauthorized, cluster.HeartbeatResponse{OK: false, Error: "Cluster Secret salah / tidak valid"})
			return
		}
		var payload cluster.HeartbeatPayload
		if err := decodeJSON(r, &payload); err != nil {
			writeJSON(w, 400, cluster.HeartbeatResponse{OK: false, Error: err.Error()})
			return
		}
		res := s.cluster.HandleHeartbeat(payload, r.RemoteAddr)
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
			BindAddr       string `json:"bindAddr"` // "127.0.0.1" or "0.0.0.0"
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
		prevBind := s.store.Get().ClusterBindAddr
		prevMode := s.store.Get().ClusterMode

		var finalSecret string
		_ = s.store.Update(func(c *config.Config) {
			c.ClusterMode = mode
			if strings.TrimSpace(body.NodeName) != "" {
				c.ClusterNodeName = strings.TrimSpace(body.NodeName)
			}
			c.ClusterHubURL = strings.TrimRight(strings.TrimSpace(body.HubURL), "/")
			c.ClusterBindAddr = bindAddr
			if body.GenerateSecret {
				c.ClusterSecret = cluster.GenerateSecret()
			} else if strings.TrimSpace(body.Secret) != "" {
				c.ClusterSecret = strings.TrimSpace(body.Secret)
			} else if mode == "hub" && strings.TrimSpace(c.ClusterSecret) == "" {
				c.ClusterSecret = cluster.GenerateSecret()
			}
			finalSecret = c.ClusterSecret
		})
		needsRestart := (mode == "hub" && bindAddr == "0.0.0.0" && (prevMode != "hub" || prevBind != "0.0.0.0"))
		s.engine.Log("info", "Pengaturan Multi-VPS Cluster diperbarui: Mode=%s, Node=%s, Bind=%s.", mode, s.store.Get().ClusterNodeName, bindAddr)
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

	// Single-Instance Ping, Seamless Handoff & In-App Updater
	s.mux.HandleFunc("/api/system/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, instance.PingResponse{
			OK:      true,
			App:     "HLMANAGER",
			Version: instance.AppVersion,
			PID:     os.Getpid(),
			URL:     s.localURL,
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
		TagName string           `json:"tag_name"`
		HTMLURL string           `json:"html_url"`
		Name    string           `json:"name"`
		Assets  []ghReleaseAsset `json:"assets"`
	}
	fetchLatestRelease := func(repo, tok string) (ghReleaseInfo, error) {
		var rel ghReleaseInfo
		apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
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
			return rel, fmt.Errorf("Gagal menghubungi GitHub Releases: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == 404 || resp.StatusCode == 401 {
			return rel, fmt.Errorf("Repo bersifat Private — isi GitHub Token (read-only) atau gunakan Update Offline dengan memilih file HLMANAGER.exe baru.")
		}
		if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil || rel.TagName == "" {
			return rel, fmt.Errorf("Respons rilis GitHub tidak valid")
		}
		return rel, nil
	}

	s.mux.HandleFunc("/api/system/check-update", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Repo  string `json:"repo"`
			Token string `json:"token"`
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
		if body.Token != "" {
			_ = s.store.Update(func(c *config.Config) {
				c.UpdateGitHubRepo = repo
				c.UpdateGitHubToken = tok
			})
		}

		rel, err := fetchLatestRelease(repo, tok)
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
		writeJSON(w, 200, map[string]any{
			"ok":              true,
			"currentVersion":  instance.AppVersion,
			"latestVersion":   strings.TrimPrefix(rel.TagName, "v"),
			"updateAvailable": updateAvail,
			"canAutoDownload": hasExe,
			"hasSha256":       hasSha,
			"releaseUrl":      rel.HTMLURL,
			"releaseName":     rel.Name,
		})
	})

	s.mux.HandleFunc("/api/system/download-update", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireUnlocked(w) {
			return
		}
		var body struct {
			Repo  string `json:"repo"`
			Token string `json:"token"`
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
		rel, err := fetchLatestRelease(repo, tok)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		var exeAsset, shaAsset *ghReleaseAsset
		for i := range rel.Assets {
			name := rel.Assets[i].Name
			if strings.EqualFold(name, "HLMANAGER.exe") {
				exeAsset = &rel.Assets[i]
			} else if exeAsset == nil && strings.EqualFold(name, "RoScale64.exe") {
				exeAsset = &rel.Assets[i]
			}
			if strings.EqualFold(name, "SHA256SUMS.txt") {
				shaAsset = &rel.Assets[i]
			}
		}
		if exeAsset == nil {
			writeErr(w, 400, "Asset HLMANAGER.exe tidak ditemukan pada rilis "+rel.TagName)
			return
		}

		downloadAsset := func(a *ghReleaseAsset, maxBytes int64) ([]byte, error) {
			dlURL := a.URL
			if dlURL == "" {
				dlURL = a.BrowserDownloadURL
			}
			req, err := http.NewRequest(http.MethodGet, dlURL, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Accept", "application/octet-stream")
			req.Header.Set("User-Agent", "HLMANAGER/"+instance.AppVersion)
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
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
			writeErr(w, 400, err.Error())
			return
		}
		if len(exeBytes) < 1024*64 || exeBytes[0] != 'M' || exeBytes[1] != 'Z' {
			writeErr(w, 400, "file yang diunduh bukan executable Windows (.exe) yang valid")
			return
		}
		shaVerified := false
		if shaAsset != nil {
			if sumBytes, serr := downloadAsset(shaAsset, 256*1024); serr == nil {
				expected := instance.ParseSHA256Sums(string(sumBytes), exeAsset.Name)
				if expected != "" {
					if verr := instance.VerifySHA256(exeBytes, expected); verr != nil {
						writeErr(w, 400, verr.Error())
						return
					}
					shaVerified = true
				}
			}
		}

		curExe, err := os.Executable()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		_, _ = s.vault.CreateRollingBackup("before-online-update")
		newExe := filepath.Join(filepath.Dir(curExe), "HLMANAGER.new.exe")
		if err := os.WriteFile(newExe, exeBytes, 0o755); err != nil {
			writeErr(w, 500, "gagal menyimpan binary update: "+err.Error())
			return
		}
		if err := instance.LaunchSelfUpdateSwap(curExe, newExe); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		msg := fmt.Sprintf("Update %s berhasil diunduh (SHA-256=%v)! HLMANAGER restart otomatis dalam 2 dtk tanpa menutup Roblox.", rel.TagName, shaVerified)
		writeJSON(w, 200, map[string]any{"ok": true, "sha256Verified": shaVerified, "message": msg})
		go func() {
			time.Sleep(400 * time.Millisecond)
			if s.onHandoff != nil {
				s.onHandoff()
			}
		}()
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
