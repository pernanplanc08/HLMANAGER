package server

import (
	"bytes"
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"roscale64/internal/accounts"
	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/optimizer"
	"roscale64/internal/rambridge"
	"roscale64/internal/telemetry"
	"roscale64/internal/winapi"
)

//go:embed web/*
var webFS embed.FS

type Server struct {
	appDir  string
	store   *config.Store
	engine  *optimizer.Engine
	holder  *mutex.Holder
	vault   *accounts.Vault
	tele    *telemetry.Manager
	bridge  *rambridge.Bridge
	mux     *http.ServeMux
	onClose func()
}

func New(appDir string, store *config.Store, engine *optimizer.Engine, holder *mutex.Holder, vault *accounts.Vault, tele *telemetry.Manager, bridge *rambridge.Bridge, onClose func()) *Server {
	s := &Server{
		appDir:  appDir,
		store:   store,
		engine:  engine,
		holder:  holder,
		vault:   vault,
		tele:    tele,
		bridge:  bridge,
		mux:     http.NewServeMux(),
		onClose: onClose,
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.mux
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
			"security":      sec,
			"system":        s.engine.Snapshot(),
			"config":        s.store.Get(),
			"mutex":         s.holder.Status(),
			"graphics":      s.engine.GetGraphicsStatus(s.appDir),
			"accounts":      accViews,
			"accountCounts": accCounts,
			"groups":        groupSummaries,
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

	// Admin Relaunch & Shutdown
	s.mux.HandleFunc("/api/system/restart-admin", func(w http.ResponseWriter, r *http.Request) {
		if winapi.IsAdmin() {
			writeJSON(w, 200, map[string]any{"ok": true, "message": "Sudah berjalan sebagai Administrator"})
			return
		}
		portArg := "--port=" + strconv.Itoa(s.store.Get().Port) + " --no-open"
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
