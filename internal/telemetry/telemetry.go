package telemetry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"roscale64/internal/config"
	"roscale64/internal/optimizer"
)

// AccountTelemetry holds Horse-Manager-style rich in-game & client metrics for a single account.
type AccountTelemetry struct {
	Username      string  `json:"username"`
	UserID        int64   `json:"userId,omitempty"`
	Source        string  `json:"source,omitempty"` // "api", "folder", "roblox_log", "presence"
	UpdatedAt     string  `json:"updatedAt,omitempty"`
	Description   string  `json:"description,omitempty"` // Optional raw override text (e.g. from Horse Manager JSON)
	Currency      float64 `json:"currency,omitempty"`
	HasCurrency   bool    `json:"hasCurrency,omitempty"`
	CurrencyLabel string  `json:"currencyLabel,omitempty"`
	RatePerHour   float64 `json:"ratePerHour,omitempty"`
	Gained        float64 `json:"gained,omitempty"`
	Level         int     `json:"level,omitempty"`
	HasLevel      bool    `json:"hasLevel,omitempty"`
	LevelPct      float64 `json:"levelPct,omitempty"`
	ETA           string  `json:"eta,omitempty"`
	FPS           float64 `json:"fps,omitempty"`
	AvgFPS        float64 `json:"avgFps,omitempty"`
	Quest         string  `json:"quest,omitempty"`

	// Official Roblox Presence & Log telemetry
	PresenceType      int    `json:"presenceType,omitempty"` // 0=Offline, 1=Website, 2=InGame, 3=Studio
	PresenceUpdatedAt string `json:"presenceUpdatedAt,omitempty"`
	LastLocation      string `json:"lastLocation,omitempty"`
	ServerJobID       string `json:"serverJobId,omitempty"`
	PlaceID           string `json:"placeId,omitempty"`
	LogError          string `json:"logError,omitempty"`

	// Internal rolling calculation state (not serialized)
	startCurrency float64
	hasStartCurr  bool
	startTime     time.Time
	fpsSum        float64
	fpsSamples    int
}

// IngestPayload is the flexible JSON payload accepted by POST /api/telemetry.
type IngestPayload struct {
	Username      string   `json:"username"`
	UserID        int64    `json:"userId,omitempty"`
	Description   string   `json:"description,omitempty"`
	Currency      *float64 `json:"currency,omitempty"`
	CurrencyLabel string   `json:"currencyLabel,omitempty"`
	RatePerHour   *float64 `json:"ratePerHour,omitempty"`
	Gained        *float64 `json:"gained,omitempty"`
	Level         *int     `json:"level,omitempty"`
	LevelPct      *float64 `json:"levelPct,omitempty"`
	ETA           string   `json:"eta,omitempty"`
	FPS           *float64 `json:"fps,omitempty"`
	AvgFPS        *float64 `json:"avgFps,omitempty"`
	Quest         string   `json:"quest,omitempty"`
}

type LogScanResult struct {
	PID         uint32
	UserID      int64
	PlaceID     string
	ServerJobID string
	LastError   string
	UpdatedAt   time.Time
}

type Manager struct {
	store *config.Store
	http  *http.Client

	mu             sync.RWMutex
	byUser         map[string]*AccountTelemetry // lowercase username -> telemetry
	byUserID       map[int64]*AccountTelemetry
	logByPID       map[uint32]*LogScanResult
	logByUserID    map[int64]*LogScanResult
	lastFolderScan time.Time
	folderFilesHit int
	stopCh         chan struct{}
	presenceNowCh  chan struct{}

	presenceURL       string
	rateLimitUntil    time.Time
	rateLimitHits     int
	lastRateLimitCode int
}

func NewManager(store *config.Store) *Manager {
	return &Manager{
		store:         store,
		http:          &http.Client{Timeout: 8 * time.Second},
		byUser:        make(map[string]*AccountTelemetry),
		byUserID:      make(map[int64]*AccountTelemetry),
		logByPID:      make(map[uint32]*LogScanResult),
		logByUserID:   make(map[int64]*LogScanResult),
		stopCh:        make(chan struct{}),
		presenceNowCh: make(chan struct{}, 1),
		presenceURL:   "https://presence.roblox.com/v1/presence/users",
	}
}

// TriggerPresenceNow requests an immediate non-blocking Presence refresh (e.g. right after Vault Unlock).
func (m *Manager) TriggerPresenceNow() {
	select {
	case m.presenceNowCh <- struct{}{}:
	default:
	}
}

func (m *Manager) Start(getUserIDs func() []int64, getAuthCookie func() string, getRobloxPIDs func() []uint32) {
	go func() {
		runPresence := func() {
			if getUserIDs == nil {
				return
			}
			ids := getUserIDs()
			if len(ids) == 0 {
				return
			}
			cookie := ""
			if getAuthCookie != nil {
				cookie = getAuthCookie()
			}
			m.PollPresence(ids, cookie)
		}

		// Immediate initial scan on startup (1s delay)
		time.Sleep(1 * time.Second)
		if cfg := m.store.Get(); strings.TrimSpace(cfg.TelemetryFolder) != "" {
			m.ScanFolder(cfg.TelemetryFolder)
		}
		if getRobloxPIDs != nil {
			if pids := getRobloxPIDs(); len(pids) > 0 {
				m.ScanRobloxLogs(pids)
			}
		}
		runPresence()

		folderTick := time.NewTicker(3 * time.Second)
		presenceTick := time.NewTicker(10 * time.Second)
		defer folderTick.Stop()
		defer presenceTick.Stop()
		for {
			select {
			case <-m.stopCh:
				return
			case <-m.presenceNowCh:
				runPresence()
			case <-folderTick.C:
				cfg := m.store.Get()
				if strings.TrimSpace(cfg.TelemetryFolder) != "" {
					m.ScanFolder(cfg.TelemetryFolder)
				}
				if getRobloxPIDs != nil {
					pids := getRobloxPIDs()
					if len(pids) > 0 {
						m.ScanRobloxLogs(pids)
					}
				}
			case <-presenceTick.C:
				runPresence()
			}
		}
	}()
}

func (m *Manager) Stop() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
}

func (m *Manager) getOrCreateLocked(username string, userID int64) *AccountTelemetry {
	key := strings.ToLower(strings.TrimSpace(username))
	var t *AccountTelemetry
	if key != "" {
		t = m.byUser[key]
	}
	if t == nil && userID > 0 {
		t = m.byUserID[userID]
	}
	if t == nil {
		t = &AccountTelemetry{
			Username:  strings.TrimSpace(username),
			UserID:    userID,
			startTime: time.Now(),
		}
	}
	if key != "" {
		if t.Username == "" {
			t.Username = strings.TrimSpace(username)
		}
		m.byUser[key] = t
	}
	if userID > 0 {
		t.UserID = userID
		m.byUserID[userID] = t
	}
	return t
}

// Ingest merges a telemetry update and auto-computes Gained, RatePerHour, and AvgFPS when omitted.
func (m *Manager) Ingest(p IngestPayload, source string) AccountTelemetry {
	m.mu.Lock()
	defer m.mu.Unlock()

	t := m.getOrCreateLocked(p.Username, p.UserID)
	t.Source = source
	t.UpdatedAt = time.Now().Format("15:04:05")

	if strings.TrimSpace(p.Description) != "" {
		t.Description = strings.TrimSpace(p.Description)
	}
	if strings.TrimSpace(p.CurrencyLabel) != "" {
		t.CurrencyLabel = strings.TrimSpace(p.CurrencyLabel)
	}
	if strings.TrimSpace(p.Quest) != "" {
		t.Quest = strings.TrimSpace(p.Quest)
	}
	if strings.TrimSpace(p.ETA) != "" {
		t.ETA = strings.TrimSpace(p.ETA)
	}

	if p.Currency != nil {
		val := *p.Currency
		if !t.hasStartCurr {
			t.startCurrency = val
			t.hasStartCurr = true
			t.startTime = time.Now()
		}
		t.Currency = val
		t.HasCurrency = true
		if p.Gained != nil {
			t.Gained = *p.Gained
		} else {
			t.Gained = val - t.startCurrency
		}
		if p.RatePerHour != nil {
			t.RatePerHour = *p.RatePerHour
		} else {
			elapsedH := time.Since(t.startTime).Hours()
			if elapsedH > 0.002 && t.Gained > 0 {
				t.RatePerHour = math.Round(t.Gained / elapsedH)
			}
		}
	} else {
		if p.Gained != nil {
			t.Gained = *p.Gained
		}
		if p.RatePerHour != nil {
			t.RatePerHour = *p.RatePerHour
		}
	}

	if p.Level != nil {
		t.Level = *p.Level
		t.HasLevel = true
	}
	if p.LevelPct != nil {
		t.LevelPct = *p.LevelPct
	}

	if p.FPS != nil && *p.FPS > 0 {
		t.FPS = *p.FPS
		t.fpsSum += *p.FPS
		t.fpsSamples++
		if p.AvgFPS != nil && *p.AvgFPS > 0 {
			t.AvgFPS = *p.AvgFPS
		} else if t.fpsSamples > 0 {
			t.AvgFPS = math.Round(t.fpsSum / float64(t.fpsSamples))
		}
	} else if p.AvgFPS != nil && *p.AvgFPS > 0 {
		t.AvgFPS = *p.AvgFPS
	}

	return *t
}

func (m *Manager) Get(username string, userID int64, pid uint32) *AccountTelemetry {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var base *AccountTelemetry
	if key := strings.ToLower(strings.TrimSpace(username)); key != "" {
		base = m.byUser[key]
	}
	if base == nil && userID > 0 {
		base = m.byUserID[userID]
	}
	logRes := m.logByPID[pid]
	if base == nil && logRes == nil {
		return nil
	}

	var out AccountTelemetry
	if base != nil {
		out = *base
	}
	if logRes != nil {
		if logRes.PlaceID != "" {
			out.PlaceID = logRes.PlaceID
		}
		if logRes.ServerJobID != "" {
			out.ServerJobID = logRes.ServerJobID
		}
		if logRes.LastError != "" {
			out.LogError = logRes.LastError
		}
	}
	return &out
}

func (m *Manager) FolderStatus() (folder string, hits int, lastScan string) {
	cfg := m.store.Get()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.lastFolderScan.IsZero() {
		lastScan = m.lastFolderScan.Format("15:04:05")
	}
	return cfg.TelemetryFolder, m.folderFilesHit, lastScan
}

func (m *Manager) ResetSession(username string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if username == "" {
		m.byUser = make(map[string]*AccountTelemetry)
		m.byUserID = make(map[int64]*AccountTelemetry)
		return
	}
	key := strings.ToLower(strings.TrimSpace(username))
	if t, ok := m.byUser[key]; ok {
		t.hasStartCurr = false
		t.Gained = 0
		t.RatePerHour = 0
		t.fpsSum = 0
		t.fpsSamples = 0
		t.startTime = time.Now()
	}
}

// ScanFolder recursively reads .json telemetry files (up to depth 3) from a user-chosen local folder.
// Safe read-only scan: skips files > 5 MB and ignores sensitive cookie/secret files.
func (m *Manager) ScanFolder(dir string) int {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0
	}
	rootClean := filepath.Clean(dir)
	rootDepth := strings.Count(rootClean, string(os.PathSeparator))
	hits := 0

	_ = filepath.WalkDir(rootClean, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		depth := strings.Count(filepath.Clean(p), string(os.PathSeparator)) - rootDepth
		if d.IsDir() {
			if depth >= 3 {
				return filepath.SkipDir
			}
			return nil
		}
		nameLower := strings.ToLower(d.Name())
		if !strings.HasSuffix(nameLower, ".json") {
			return nil
		}
		// Never touch cookie/vault/password files
		if strings.Contains(nameLower, "cookie") || strings.Contains(nameLower, "vault") || strings.Contains(nameLower, "secret") || strings.Contains(nameLower, "password") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() <= 0 || info.Size() > 5*1024*1024 {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		stem := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
		hits += m.parseFlexibleJSON(raw, stem)
		return nil
	})

	m.mu.Lock()
	m.lastFolderScan = time.Now()
	m.folderFilesHit = hits
	m.mu.Unlock()
	return hits
}

func (m *Manager) FindRunningPIDForUser(username string, userID int64, activePIDs map[uint32]optimizer.ClientInstance, usedPIDs map[uint32]bool) uint32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if userID > 0 {
		if lr := m.logByUserID[userID]; lr != nil && lr.PID != 0 && !usedPIDs[lr.PID] {
			if _, alive := activePIDs[lr.PID]; alive {
				return lr.PID
			}
		}
	}
	return 0
}

// LookupExternalPID resolves any known UserID, Username, or telemetry for a running Roblox PID
// launched outside HLMANAGER (for example via Volt Executor Account Manager).
func (m *Manager) LookupExternalPID(pid uint32) (string, int64, *AccountTelemetry) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	lr := m.logByPID[pid]
	if lr == nil {
		return "", 0, nil
	}
	var tele *AccountTelemetry
	var uname string
	if lr.UserID > 0 {
		if t := m.byUserID[lr.UserID]; t != nil {
			cp := *t
			tele = &cp
			uname = cp.Username
		}
	}
	if tele == nil && (lr.PlaceID != "" || lr.ServerJobID != "" || lr.LastError != "") {
		tele = &AccountTelemetry{
			UserID:      lr.UserID,
			Source:      "roblox_log",
			PlaceID:     lr.PlaceID,
			ServerJobID: lr.ServerJobID,
			LogError:    lr.LastError,
			UpdatedAt:   lr.UpdatedAt.Format("15:04:05"),
		}
	} else if tele != nil {
		if lr.PlaceID != "" && tele.PlaceID == "" {
			tele.PlaceID = lr.PlaceID
		}
		if lr.ServerJobID != "" && tele.ServerJobID == "" {
			tele.ServerJobID = lr.ServerJobID
		}
		if lr.LastError != "" {
			tele.LogError = lr.LastError
		}
	}
	return uname, lr.UserID, tele
}

func (m *Manager) parseFlexibleJSON(raw []byte, fileStem string) int {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0
	}
	count := 0
	if trimmed[0] == '[' {
		var arr []map[string]any
		if json.Unmarshal(trimmed, &arr) == nil {
			for _, obj := range arr {
				if p, ok := extractPayloadFromMap(obj, ""); ok {
					m.Ingest(p, "folder")
					count++
				}
			}
		}
		return count
	}
	if trimmed[0] == '{' {
		var obj map[string]any
		if json.Unmarshal(trimmed, &obj) != nil {
			return 0
		}
		// Case 1: Single account object (has username/currency/level/fps/description)
		if p, ok := extractPayloadFromMap(obj, fileStem); ok {
			m.Ingest(p, "folder")
			return 1
		}
		// Case 2: Wrapper object like {"accounts": [...]} or {"username1": {...}, "username2": {...}}
		for k, v := range obj {
			switch tv := v.(type) {
			case map[string]any:
				if p, ok := extractPayloadFromMap(tv, k); ok {
					m.Ingest(p, "folder")
					count++
				}
			case []any:
				for _, elem := range tv {
					if em, ok := elem.(map[string]any); ok {
						if p, ok := extractPayloadFromMap(em, ""); ok {
							m.Ingest(p, "folder")
							count++
						}
					}
				}
			}
		}
	}
	return count
}

func extractPayloadFromMap(obj map[string]any, fallbackUser string) (IngestPayload, bool) {
	low := make(map[string]any, len(obj))
	for k, v := range obj {
		low[strings.ToLower(k)] = v
	}

	getStr := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := low[k]; ok && v != nil {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}
	getFloat := func(keys ...string) *float64 {
		for _, k := range keys {
			if v, ok := low[k]; ok && v != nil {
				switch n := v.(type) {
				case float64:
					cp := n
					return &cp
				case string:
					cleaned := strings.ReplaceAll(strings.TrimSpace(n), ",", "")
					if f, err := strconv.ParseFloat(cleaned, 64); err == nil {
						return &f
					}
				}
			}
		}
		return nil
	}
	getInt := func(keys ...string) *int {
		if f := getFloat(keys...); f != nil {
			iv := int(math.Round(*f))
			return &iv
		}
		return nil
	}

	user := getStr("username", "user", "name", "account", "accountname", "player")
	if user == "" && fallbackUser != "" && !strings.EqualFold(fallbackUser, "accounts") && !strings.EqualFold(fallbackUser, "data") && !strings.EqualFold(fallbackUser, "status") {
		user = fallbackUser
	}
	var uid int64
	if f := getFloat("userid", "user_id", "uid"); f != nil {
		uid = int64(*f)
	}

	p := IngestPayload{
		Username:      user,
		UserID:        uid,
		Description:   getStr("description", "desc", "summary", "info"),
		Currency:      getFloat("currency", "rain", "coins", "coin", "cash", "money", "beli", "gems", "gold", "yen", "points", "balance"),
		CurrencyLabel: getStr("currencylabel", "currency_label"),
		RatePerHour:   getFloat("rateperhour", "rate_per_hour", "perhour", "per_hour", "rainperhour", "coinsperhour", "rate"),
		Gained:        getFloat("gained", "earned", "delta", "profit"),
		Level:         getInt("level", "lv", "lvl"),
		LevelPct:      getFloat("levelpct", "level_pct", "exppct", "exp_pct", "progress", "pct"),
		ETA:           getStr("eta", "nextlevel", "next_level", "timeleft", "timer"),
		FPS:           getFloat("fps"),
		AvgFPS:        getFloat("avgfps", "avg_fps"),
		Quest:         getStr("quest", "currentquest", "activity", "statustext", "task"),
	}

	hasMetric := p.Description != "" || p.Currency != nil || p.Level != nil || p.FPS != nil || p.Quest != ""
	if (p.Username == "" && p.UserID == 0) || !hasMetric {
		return p, false
	}
	return p, true
}

// PollPresence queries official Roblox Presence API in chunks of 50 userIds (supports 100s of accounts).
// Passing a valid authCookie lets Roblox return accurate game titles (lastLocation) and placeId.
func (m *Manager) PollPresence(userIDs []int64, authCookie string) {
	if len(userIDs) == 0 {
		return
	}
	const batchSize = 50
	for start := 0; start < len(userIDs); start += batchSize {
		end := start + batchSize
		if end > len(userIDs) {
			end = len(userIDs)
		}
		m.pollPresenceBatch(userIDs[start:end], authCookie)
	}
}

// RateLimitInfo describes the current Roblox Presence API circuit-breaker state.
type RateLimitInfo struct {
	Limited      bool `json:"limited"`
	RemainingSec int  `json:"remainingSec"`
	Hits         int  `json:"hits"`
	LastCode     int  `json:"lastCode,omitempty"`
}

func (m *Manager) RateLimitStatus() RateLimitInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rem := int(time.Until(m.rateLimitUntil).Seconds())
	if rem < 0 {
		rem = 0
	}
	return RateLimitInfo{
		Limited:      rem > 0,
		RemainingSec: rem,
		Hits:         m.rateLimitHits,
		LastCode:     m.lastRateLimitCode,
	}
}

func (m *Manager) pollPresenceBatch(batch []int64, authCookie string) {
	m.mu.RLock()
	inCooldown := time.Now().Before(m.rateLimitUntil)
	m.mu.RUnlock()
	if inCooldown {
		return
	}

	body, _ := json.Marshal(map[string]any{"userIds": batch})
	req, err := http.NewRequest(http.MethodPost, m.presenceURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if authCookie != "" {
		req.Header.Set("Cookie", ".ROBLOSECURITY="+authCookie)
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		m.mu.Lock()
		m.rateLimitHits++
		m.lastRateLimitCode = resp.StatusCode
		backoffSec := 15 << min(m.rateLimitHits-1, 3) // 15s, 30s, 60s, 120s max
		if backoffSec > 120 {
			backoffSec = 120
		}
		m.rateLimitUntil = time.Now().Add(time.Duration(backoffSec) * time.Second)
		m.mu.Unlock()
		return
	}
	if resp.StatusCode != http.StatusOK {
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	var parsed struct {
		UserPresences []struct {
			UserID           int64  `json:"userId"`
			UserPresenceType int    `json:"userPresenceType"`
			LastLocation     string `json:"lastLocation"`
			PlaceID          *int64 `json:"placeId"`
			GameID           string `json:"gameId"`
		} `json:"userPresences"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}

	nowStr := time.Now().Format("15:04:05")
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rateLimitHits = 0
	m.rateLimitUntil = time.Time{}
	m.lastRateLimitCode = 0
	for _, up := range parsed.UserPresences {
		t := m.getOrCreateLocked("", up.UserID)
		t.PresenceType = up.UserPresenceType
		t.PresenceUpdatedAt = nowStr
		if up.UserPresenceType == 0 {
			// Explicitly offline: clear stale in-game location so UI reflects OFFLINE accurately!
			t.LastLocation = ""
			t.PlaceID = ""
			t.ServerJobID = ""
		} else {
			if up.LastLocation != "" {
				t.LastLocation = up.LastLocation
			}
			if up.PlaceID != nil && *up.PlaceID > 0 {
				t.PlaceID = strconv.FormatInt(*up.PlaceID, 10)
			}
			if up.GameID != "" {
				t.ServerJobID = up.GameID
			}
		}
	}
}

var (
	reLogJoin   = regexp.MustCompile(`Joining game '([0-9a-fA-F\-]{36})'\s+place\s+(\d{4,20})`)
	reLogError  = regexp.MustCompile(`(?i)(Error\s*(?:Code)?\s*[:=]?\s*(267|273|277|278|279|266|268|272)|Connection lost|You were kicked|Disconnected from game)`)
	reLogUserID = regexp.MustCompile(`(?i)(?:"userId"\s*:\s*|userid\s*[=:]\s*|userId\s*[=:]\s*)(\d{5,15})`)
)

// ScanRobloxLogs reads recent %LOCALAPPDATA%\Roblox\logs files to detect UserID, Place/JobId, and disconnect errors.
func (m *Manager) ScanRobloxLogs(activePIDs []uint32) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return
	}
	logDir := filepath.Join(base, "Roblox", "logs")
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return
	}

	type logFile struct {
		path string
		mod  time.Time
		pid  uint32
	}
	pidSet := make(map[uint32]bool, len(activePIDs))
	for _, p := range activePIDs {
		pidSet[p] = true
	}

	var recent []logFile
	cutoff := time.Now().Add(-3 * time.Hour)
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".log") {
			continue
		}
		info, err := ent.Info()
		if err != nil || info.ModTime().Before(cutoff) {
			continue
		}
		var matchedPID uint32
		for p := range pidSet {
			if strings.Contains(ent.Name(), strconv.FormatUint(uint64(p), 10)) ||
				strings.Contains(strings.ToLower(ent.Name()), strings.ToLower(strconv.FormatUint(uint64(p), 16))) {
				matchedPID = p
				break
			}
		}
		recent = append(recent, logFile{path: filepath.Join(logDir, ent.Name()), mod: info.ModTime(), pid: matchedPID})
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].mod.After(recent[j].mod) })
	if len(recent) > 35 {
		recent = recent[:35]
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, lf := range recent {
		tail := readTail(lf.path, 24*1024)
		if tail == "" {
			continue
		}
		res := &LogScanResult{PID: lf.pid, UpdatedAt: lf.mod}
		if matches := reLogJoin.FindAllStringSubmatch(tail, -1); len(matches) > 0 {
			last := matches[len(matches)-1]
			res.ServerJobID = last[1]
			res.PlaceID = last[2]
		}
		if matches := reLogError.FindAllStringSubmatch(tail, -1); len(matches) > 0 {
			last := matches[len(matches)-1]
			if len(last) >= 3 && last[2] != "" {
				res.LastError = fmt.Sprintf("Error %s", last[2])
			} else {
				res.LastError = last[1]
			}
		}
		if matches := reLogUserID.FindAllStringSubmatch(tail, -1); len(matches) > 0 {
			if uid, err := strconv.ParseInt(matches[len(matches)-1][1], 10, 64); err == nil && uid > 0 {
				res.UserID = uid
			}
		}
		if lf.pid != 0 {
			m.logByPID[lf.pid] = res
		}
		if res.UserID > 0 {
			if prev := m.logByUserID[res.UserID]; prev == nil || res.UpdatedAt.After(prev.UpdatedAt) {
				m.logByUserID[res.UserID] = res
			}
		}
	}
}

func readTail(path string, maxBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return ""
	}
	offset := int64(0)
	if st.Size() > maxBytes {
		offset = st.Size() - maxBytes
	}
	buf := make([]byte, st.Size()-offset)
	n, _ := f.ReadAt(buf, offset)
	return string(buf[:n])
}
