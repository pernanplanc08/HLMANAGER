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
	"roscale64/internal/winapi"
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
	Activity      string  `json:"activity,omitempty"`
	ExpPerHour    float64 `json:"expPerHour,omitempty"`
	QuestsDone    int     `json:"questsDone,omitempty"`
	BoostTickets  string  `json:"boostTickets,omitempty"`
	CapsulePoints string  `json:"capsulePoints,omitempty"`
	SessionSec    int64   `json:"sessionSec,omitempty"`
	ScriptVer     string  `json:"scriptVer,omitempty"`

	// v3.9 Universal Multi-Game TrackStat & Client Health
	Stats            map[string]string `json:"stats,omitempty"`
	PingMs           int               `json:"pingMs,omitempty"`
	ServerPlayers    int               `json:"serverPlayers,omitempty"`
	AfkStuck         bool              `json:"afkStuck,omitempty"`
	Render3DDisabled bool              `json:"render3dDisabled,omitempty"`
	LoadingStuck     bool              `json:"loadingStuck,omitempty"`

	// Official Roblox Presence & Log telemetry
	PresenceType      int    `json:"presenceType,omitempty"` // 0=Offline, 1=Website, 2=InGame, 3=Studio
	PresenceUpdatedAt string `json:"presenceUpdatedAt,omitempty"`
	LastLocation      string `json:"lastLocation,omitempty"`
	GameName          string `json:"gameName,omitempty"`
	ServerJobID       string `json:"serverJobId,omitempty"`
	PlaceID           string `json:"placeId,omitempty"`
	LogError          string `json:"logError,omitempty"`
	LogErrorCode      string `json:"logErrorCode,omitempty"`
	LogErrorKind      string `json:"logErrorKind,omitempty"`   // "banned", "kicked", "reconnect"
	LogErrorReason    string `json:"logErrorReason,omitempty"` // Short extracted reason
	LogErrorSig       string `json:"-"`                        // Unique log file + error code signature for strike deduplication
	LiveHealthy       bool   `json:"-"`                        // True when fresh Lua telemetry (FPS > 0, <= 45s) confirms active in-game session

	// Internal rolling calculation state (not serialized)
	startCurrency    float64
	hasStartCurr     bool
	startTime        time.Time
	lastLiveIngestAt time.Time
	fpsSum           float64
	fpsSamples       int
	luaErrAt         time.Time
	luaErrLabel      string
	luaErrCode       string
	luaErrKind       string
	luaErrReason     string
	luaErrSig        string
}

// LuaCommand is a safe 2-way in-game command returned to Lua v4.0 clients in the POST /api/telemetry response.
type LuaCommand struct {
	ID       string `json:"id"`
	Action   string `json:"action"` // "render_off", "render_on", "server_hop", "rejoin_same", "rejoin_place"
	PlaceID  string `json:"placeId,omitempty"`
	JobID    string `json:"jobId,omitempty"`
	IssuedAt int64  `json:"issuedAt"`
}

// IngestPayload is the flexible JSON payload accepted by POST /api/telemetry.
type IngestPayload struct {
	Username         string            `json:"username"`
	UserID           int64             `json:"userId,omitempty"`
	Description      string            `json:"description,omitempty"`
	Currency         *float64          `json:"currency,omitempty"`
	CurrencyLabel    string            `json:"currencyLabel,omitempty"`
	RatePerHour      *float64          `json:"ratePerHour,omitempty"`
	Gained           *float64          `json:"gained,omitempty"`
	Level            *int              `json:"level,omitempty"`
	LevelPct         *float64          `json:"levelPct,omitempty"`
	ETA              string            `json:"eta,omitempty"`
	FPS              *float64          `json:"fps,omitempty"`
	AvgFPS           *float64          `json:"avgFps,omitempty"`
	Quest            string            `json:"quest,omitempty"`
	Activity         string            `json:"activity,omitempty"`
	ExpPerHour       *float64          `json:"expPerHour,omitempty"`
	QuestsDone       *int              `json:"questsDone,omitempty"`
	BoostTickets     string            `json:"boostTickets,omitempty"`
	CapsulePoints    string            `json:"capsulePoints,omitempty"`
	SessionSec       *int64            `json:"sessionSec,omitempty"`
	ScriptVer        string            `json:"scriptVer,omitempty"`
	Stats            map[string]string `json:"stats,omitempty"`
	PingMs           *int              `json:"pingMs,omitempty"`
	ServerPlayers    *int              `json:"serverPlayers,omitempty"`
	AfkStuck         *bool             `json:"afkStuck,omitempty"`
	Render3DDisabled *bool             `json:"render3dDisabled,omitempty"`
	LoadingStuck     *bool             `json:"loadingStuck,omitempty"`
	PlaceID          string            `json:"placeId,omitempty"`
	ServerJobID      string            `json:"jobId,omitempty"`
	EventType        string            `json:"eventType,omitempty"` // "heartbeat" | "error_prompt"
	LuaErrorCode     string            `json:"luaErrorCode,omitempty"`
	LuaErrorTitle    string            `json:"luaErrorTitle,omitempty"`
	LuaErrorMessage  string            `json:"luaErrorMessage,omitempty"`
}

type LogScanResult struct {
	PID         uint32
	UserID      int64
	Username    string
	PlaceID     string
	ServerJobID string
	LastError   string
	ErrorCode   string
	ErrorKind   string // "banned", "kicked", "reconnect"
	ErrorReason string
	LogPath     string
	UpdatedAt   time.Time
}

type Manager struct {
	store *config.Store
	http  *http.Client

	mu             sync.RWMutex
	byUser         map[string]*AccountTelemetry // lowercase username -> telemetry
	byUserID       map[int64]*AccountTelemetry
	luaCmds        map[string][]LuaCommand // lowercase username -> pending safe Lua v4.0 commands
	logByPID       map[uint32]*LogScanResult
	logByUserID    map[int64]*LogScanResult
	logByUsername  map[string]*LogScanResult
	placeNameCache map[string]string
	placeFetchAt   map[string]time.Time
	placeCachePath string
	selfPollAt     map[int64]time.Time
	cookieLookup   func(int64) string
	lastFolderScan time.Time
	folderFilesHit int
	stopCh         chan struct{}
	presenceNowCh  chan struct{}

	presenceURL        string
	universeAPIURL     string
	gamesAPIURL        string
	placeDetailsAPIURL string
	rateLimitUntil      time.Time
	rateLimitHits       int
	lastRateLimitCode   int
	autoRenderOffAt     map[string]time.Time
	manualRenderOnUntil map[string]time.Time
}

func NewManager(store *config.Store) *Manager {
	return &Manager{
		store:               store,
		http:                &http.Client{Timeout: 8 * time.Second},
		byUser:              make(map[string]*AccountTelemetry),
		byUserID:            make(map[int64]*AccountTelemetry),
		luaCmds:             make(map[string][]LuaCommand),
		autoRenderOffAt:     make(map[string]time.Time),
		manualRenderOnUntil: make(map[string]time.Time),
		logByPID:            make(map[uint32]*LogScanResult),
		logByUserID:         make(map[int64]*LogScanResult),
		logByUsername:       make(map[string]*LogScanResult),
		placeNameCache:      make(map[string]string),
		placeFetchAt:        make(map[string]time.Time),
		selfPollAt:          make(map[int64]time.Time),
		stopCh:              make(chan struct{}),
		presenceNowCh:       make(chan struct{}, 1),
		presenceURL:         "https://presence.roblox.com/v1/presence/users",
		universeAPIURL:      "https://apis.roblox.com/universes/v1/places/%s/universe",
		gamesAPIURL:         "https://games.roblox.com/v1/games?universeIds=%d",
		placeDetailsAPIURL:  "https://games.roblox.com/v1/games/multiget-place-details?placeIds=%s",
	}
}

// SetAppDir enables persistent disk caching of resolved PlaceID -> GameName mappings (place-cache.json).
func (m *Manager) SetAppDir(appDir string) {
	if strings.TrimSpace(appDir) == "" {
		return
	}
	p := filepath.Join(appDir, "place-cache.json")
	m.mu.Lock()
	m.placeCachePath = p
	m.mu.Unlock()

	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return
	}
	var cached map[string]string
	if json.Unmarshal(raw, &cached) != nil {
		return
	}
	m.mu.Lock()
	for k, v := range cached {
		if k != "" && v != "" && !isGenericLocation(v) {
			m.placeNameCache[k] = v
		}
	}
	m.mu.Unlock()
}

func (m *Manager) savePlaceCacheSnapshot() {
	m.mu.RLock()
	p := m.placeCachePath
	if p == "" || len(m.placeNameCache) == 0 {
		m.mu.RUnlock()
		return
	}
	cp := make(map[string]string, len(m.placeNameCache))
	for k, v := range m.placeNameCache {
		cp[k] = v
	}
	m.mu.RUnlock()

	raw, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// EnsurePlaceName returns the cached game name for placeID if available, or triggers
// an async PlaceID -> GameName resolution in the background.
func (m *Manager) EnsurePlaceName(placeID string) string {
	placeID = strings.TrimSpace(placeID)
	if placeID == "" {
		return ""
	}
	m.mu.RLock()
	name := m.placeNameCache[placeID]
	m.mu.RUnlock()
	if name != "" {
		return name
	}
	m.resolvePlaceNameAsync(placeID)
	return ""
}

// SetCookieLookup registers an optional per-account cookie lookup used for self-presence
// fallback so Roblox returns full game titles (lastLocation + placeId) even for non-friend / Volt accounts.
func (m *Manager) SetCookieLookup(fn func(int64) string) {
	m.mu.Lock()
	m.cookieLookup = fn
	m.mu.Unlock()
}

// TriggerPresenceNow requests an immediate non-blocking Presence refresh (e.g. right after Vault Unlock).
func (m *Manager) TriggerPresenceNow() {
	select {
	case m.presenceNowCh <- struct{}{}:
	default:
	}
}

var allowedLuaCmdActions = map[string]bool{
	"render_off":   true,
	"render_on":    true,
	"server_hop":   true,
	"rejoin_same":  true,
	"rejoin_place": true,
}

// EnqueueLuaCommand queues a safe 2-way in-game command to be delivered to a Lua v4.0 client on its next heartbeat.
func (m *Manager) EnqueueLuaCommand(username string, cmd LuaCommand) bool {
	key := strings.ToLower(strings.TrimSpace(username))
	act := strings.ToLower(strings.TrimSpace(cmd.Action))
	if key == "" || !allowedLuaCmdActions[act] {
		return false
	}
	cmd.Action = act
	cmd.PlaceID = strings.TrimSpace(cmd.PlaceID)
	cmd.JobID = strings.TrimSpace(cmd.JobID)
	if cmd.IssuedAt <= 0 {
		cmd.IssuedAt = time.Now().Unix()
	}
	if cmd.ID == "" {
		cmd.ID = fmt.Sprintf("lua-%d-%s", cmd.IssuedAt, act)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if act == "render_on" {
		m.manualRenderOnUntil[key] = time.Now().Add(30 * time.Minute)
	} else if act == "render_off" {
		delete(m.manualRenderOnUntil, key)
	}
	q := append(m.luaCmds[key], cmd)
	if len(q) > 8 {
		q = q[len(q)-8:]
	}
	m.luaCmds[key] = q
	return true
}

// MaybeAutoRenderOff enqueues render_off once per cooldown window when AutoRender3DOff is active
// and the client reports 3D rendering is still enabled (unless user manually requested render_on).
func (m *Manager) MaybeAutoRenderOff(username string, alreadyOff bool) bool {
	if alreadyOff {
		return false
	}
	key := strings.ToLower(strings.TrimSpace(username))
	if key == "" {
		return false
	}
	now := time.Now()
	m.mu.Lock()
	if until, ok := m.manualRenderOnUntil[key]; ok && now.Before(until) {
		m.mu.Unlock()
		return false
	}
	if last, ok := m.autoRenderOffAt[key]; ok && now.Sub(last) < 60*time.Second {
		m.mu.Unlock()
		return false
	}
	m.autoRenderOffAt[key] = now
	m.mu.Unlock()
	return m.EnqueueLuaCommand(username, LuaCommand{Action: "render_off"})
}

// DrainLuaCommands returns and removes all unexpired (<120s) queued Lua commands for username.
func (m *Manager) DrainLuaCommands(username string) []LuaCommand {
	key := strings.ToLower(strings.TrimSpace(username))
	if key == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	raw := m.luaCmds[key]
	if len(raw) == 0 {
		return nil
	}
	delete(m.luaCmds, key)
	cutoff := time.Now().Unix() - 120
	var out []LuaCommand
	for _, c := range raw {
		if c.IssuedAt >= cutoff {
			out = append(out, c)
		}
	}
	return out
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
			m.pollSelfPresenceForMissingLocations(ids)
		}

		// Immediate initial scan on startup (1s delay)
		time.Sleep(1 * time.Second)
		if cfg := m.store.Get(); strings.TrimSpace(cfg.TelemetryFolder) != "" {
			m.ScanFolder(cfg.TelemetryFolder)
		}
		if getRobloxPIDs != nil {
			m.ScanRobloxLogs(getRobloxPIDs())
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
					m.ScanRobloxLogs(getRobloxPIDs())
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

func isLegacyZombieNoise(p IngestPayload) bool {
	if strings.TrimSpace(p.ScriptVer) != "" {
		return false
	}
	eta := strings.ToLower(strings.TrimSpace(p.ETA))
	boost := strings.TrimSpace(p.BoostTickets)
	quest := strings.TrimSpace(p.Quest)
	// Exact fingerprint of v3.4.0 hidden Way2DXY settings panel bug
	if eta == "in" {
		return true
	}
	if boost == "6" && quest == "1" {
		return true
	}
	return false
}

var reNumericErrCode = regexp.MustCompile(`\b(600|601|602|266|267|268|272|273|274|277|278|279|291|292|403|524|529|773)\b`)

func sanitizeTrackStats(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if len(out) >= 12 {
			break
		}
		ck := strings.TrimSpace(k)
		if ck == "" {
			continue
		}
		low := strings.ToLower(ck)
		if strings.Contains(low, "cookie") || strings.Contains(low, "token") || strings.Contains(low, "secret") || strings.Contains(low, "password") {
			continue
		}
		if len(ck) > 32 {
			ck = ck[:32]
		}
		cv := strings.TrimSpace(optimizer.SanitizeLogMessage(in[k]))
		if cv == "" {
			continue
		}
		if len(cv) > 48 {
			cv = cv[:48]
		}
		out[ck] = cv
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func classifyLuaErrorPrompt(codeRaw, titleRaw, msgRaw string) (code, kind, label, reason string) {
	code = strings.TrimSpace(codeRaw)
	title := strings.TrimSpace(optimizer.SanitizeLogMessage(titleRaw))
	msg := strings.TrimSpace(optimizer.SanitizeLogMessage(msgRaw))
	combined := strings.TrimSpace(strings.Join([]string{title, msg}, " — "))
	if title == "" {
		combined = msg
	} else if msg == "" {
		combined = title
	}
	if code == "" {
		if m := reNumericErrCode.FindStringSubmatch(combined); len(m) >= 2 {
			code = m[1]
		}
	}
	// Check text phrases first so script-based bans via Player:Kick("You have been permanently banned...")
	// are accurately classified as "banned" instead of generic "kicked" (267)!
	txtCode, txtKind, txtLabel, txtReason := classifyDisconnectReasonText(combined)
	if txtKind == "banned" {
		if code == "" {
			code = txtCode
		}
		if code == "600" || code == "601" || code == "602" {
			return code, "banned", fmt.Sprintf("BANNED (%s)", code), txtReason
		}
		return code, "banned", fmt.Sprintf("BANNED (%s)", code), txtReason
	}
	if code != "" {
		k, lbl, defReason := classifyErrorCode(code)
		cleanReason := msg
		if cleanReason == "" {
			cleanReason = combined
		}
		if cleanReason == "" {
			cleanReason = defReason
		}
		if len(cleanReason) > 120 {
			cleanReason = cleanReason[:120]
		}
		return code, k, lbl, cleanReason
	}
	return txtCode, txtKind, txtLabel, txtReason
}

// Ingest merges a telemetry update and auto-computes Gained, RatePerHour, and AvgFPS when omitted.
func (m *Manager) Ingest(p IngestPayload, source string) AccountTelemetry {
	var resolvePlaceID string

	m.mu.Lock()
	t := m.getOrCreateLocked(p.Username, p.UserID)

	inVer := strings.TrimSpace(p.ScriptVer)
	if source == "api" {
		if isLegacyZombieNoise(p) {
			cp := *t
			m.mu.Unlock()
			return cp
		}
		// Once an account reports from a versioned script (e.g. 3.9.0), ignore older/unversioned zombie loops.
		if t.ScriptVer != "" && (inVer == "" || inVer < t.ScriptVer) {
			cp := *t
			m.mu.Unlock()
			return cp
		}
		if inVer != "" && inVer != t.ScriptVer {
			t.ScriptVer = inVer
			// Clear stale optional overlay fields left over from older script versions
			t.BoostTickets = ""
			t.CapsulePoints = ""
			t.Quest = ""
			t.ETA = ""
			t.LevelPct = 0
		}
	}

	t.Source = source
	t.UpdatedAt = time.Now().Format("15:04:05")

	if pidStr := strings.TrimSpace(p.PlaceID); pidStr != "" && pidStr != "0" {
		t.PlaceID = pidStr
		if m.placeNameCache[pidStr] == "" {
			resolvePlaceID = pidStr
		}
	}
	if jidStr := strings.TrimSpace(p.ServerJobID); jidStr != "" {
		t.ServerJobID = jidStr
	}

	// Real-time Lua ErrorPrompt hook (Ban / Kick / Disconnect detected immediately in-game)
	isErrEvent := strings.EqualFold(strings.TrimSpace(p.EventType), "error_prompt") ||
		strings.TrimSpace(p.LuaErrorCode) != "" ||
		strings.TrimSpace(p.LuaErrorMessage) != ""
	if isErrEvent {
		code, kind, label, reason := classifyLuaErrorPrompt(p.LuaErrorCode, p.LuaErrorTitle, p.LuaErrorMessage)
		t.luaErrAt = time.Now()
		t.luaErrCode = code
		t.luaErrKind = kind
		t.luaErrLabel = label
		t.luaErrReason = reason
		t.luaErrSig = fmt.Sprintf("lua|%s|%d", code, t.luaErrAt.Unix()/30)
		t.LogError = label
		t.LogErrorCode = code
		t.LogErrorKind = kind
		t.LogErrorReason = reason
		t.LogErrorSig = t.luaErrSig
		t.lastLiveIngestAt = time.Time{}
		t.LiveHealthy = false
		cp := *t
		m.mu.Unlock()
		if resolvePlaceID != "" {
			m.resolvePlaceNameAsync(resolvePlaceID)
		}
		return cp
	}

	if source == "api" {
		t.lastLiveIngestAt = time.Now()
		// Clear stale Lua ErrorPrompt state once a fresh healthy in-game heartbeat resumes
		if p.FPS != nil && *p.FPS > 0 {
			t.luaErrAt = time.Time{}
			t.luaErrCode = ""
			t.luaErrKind = ""
			t.luaErrLabel = ""
			t.luaErrReason = ""
			t.luaErrSig = ""
			if strings.HasPrefix(t.LogErrorSig, "lua|") {
				t.LogError = ""
				t.LogErrorCode = ""
				t.LogErrorKind = ""
				t.LogErrorReason = ""
				t.LogErrorSig = ""
			}
		}
	}

	if len(p.Stats) > 0 {
		if clean := sanitizeTrackStats(p.Stats); len(clean) > 0 {
			t.Stats = clean
		}
	}
	if p.PingMs != nil && *p.PingMs >= 0 && *p.PingMs < 60000 {
		t.PingMs = *p.PingMs
	}
	if p.ServerPlayers != nil && *p.ServerPlayers >= 0 && *p.ServerPlayers < 1000 {
		t.ServerPlayers = *p.ServerPlayers
	}
	if p.AfkStuck != nil {
		t.AfkStuck = *p.AfkStuck
	}
	if p.Render3DDisabled != nil {
		t.Render3DDisabled = *p.Render3DDisabled
	}
	if p.LoadingStuck != nil {
		t.LoadingStuck = *p.LoadingStuck
	}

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
	if strings.TrimSpace(p.Activity) != "" {
		t.Activity = strings.TrimSpace(p.Activity)
	}
	if p.ExpPerHour != nil && *p.ExpPerHour >= 0 {
		t.ExpPerHour = *p.ExpPerHour
	}
	if p.QuestsDone != nil && *p.QuestsDone >= 0 {
		t.QuestsDone = *p.QuestsDone
	}
	if strings.TrimSpace(p.BoostTickets) != "" {
		t.BoostTickets = strings.TrimSpace(p.BoostTickets)
	}
	if strings.TrimSpace(p.CapsulePoints) != "" {
		t.CapsulePoints = strings.TrimSpace(p.CapsulePoints)
	}
	if p.SessionSec != nil && *p.SessionSec >= 0 {
		t.SessionSec = *p.SessionSec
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

	cp := *t
	m.mu.Unlock()
	if resolvePlaceID != "" {
		m.resolvePlaceNameAsync(resolvePlaceID)
	}
	return cp
}

func isGenericLocation(loc string) bool {
	s := strings.ToLower(strings.TrimSpace(loc))
	return s == "" || s == "playing" || s == "in game" || s == "in-game" || s == "website" || s == "game" || s == "roblox"
}

func (m *Manager) Get(username string, userID int64, pid uint32) *AccountTelemetry {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := strings.ToLower(strings.TrimSpace(username))
	var base *AccountTelemetry
	if key != "" {
		base = m.byUser[key]
	}
	if base == nil && userID > 0 {
		base = m.byUserID[userID]
	}

	var logRes *LogScanResult
	if pid > 0 {
		if cand := m.logByPID[pid]; cand != nil {
			// Guard against cross-account log mismatch during simultaneous multi-client launches:
			// reject PID-mapped log if its UserID or Username explicitly belongs to another account.
			uidMismatch := userID > 0 && cand.UserID > 0 && cand.UserID != userID
			nameMismatch := key != "" && cand.Username != "" && !strings.EqualFold(cand.Username, key)
			if !uidMismatch && !nameMismatch {
				logRes = cand
			}
		}
	}
	if logRes == nil && userID > 0 {
		if lr := m.logByUserID[userID]; lr != nil && time.Since(lr.UpdatedAt) <= 30*time.Minute {
			logRes = lr
		}
	}
	if logRes == nil && key != "" {
		if lr := m.logByUsername[key]; lr != nil && time.Since(lr.UpdatedAt) <= 30*time.Minute {
			logRes = lr
		}
	}

	if base == nil && logRes == nil {
		return nil
	}

	var out AccountTelemetry
	if base != nil {
		out = *base
		if len(base.Stats) > 0 {
			cpStats := make(map[string]string, len(base.Stats))
			for k, v := range base.Stats {
				cpStats[k] = v
			}
			out.Stats = cpStats
		}
	}
	liveIngestFresh := !out.lastLiveIngestAt.IsZero() && time.Since(out.lastLiveIngestAt) <= 45*time.Second && out.FPS > 0
	out.LiveHealthy = liveIngestFresh

	luaErrFresh := !out.luaErrAt.IsZero() && time.Since(out.luaErrAt) <= 30*time.Minute && out.luaErrLabel != ""
	if luaErrFresh && !liveIngestFresh {
		// Authoritative real-time Lua ErrorPrompt hook overrides stale logs & delayed Presence API
		out.LogError = out.luaErrLabel
		out.LogErrorCode = out.luaErrCode
		out.LogErrorKind = out.luaErrKind
		out.LogErrorReason = out.luaErrReason
		out.LogErrorSig = out.luaErrSig
		out.LiveHealthy = false
	} else if logRes != nil {
		if logRes.PlaceID != "" && (out.PlaceID == "" || pid > 0) {
			out.PlaceID = logRes.PlaceID
		}
		if logRes.ServerJobID != "" && (out.ServerJobID == "" || pid > 0) {
			out.ServerJobID = logRes.ServerJobID
		}
		// Never flag disconnect/kick/ban while Roblox Presence API confirms In-Game OR live Lua telemetry (FPS > 0) is active!
		if logRes.LastError != "" && out.PresenceType != 2 && !liveIngestFresh && (pid > 0 || time.Since(logRes.UpdatedAt) <= 25*time.Minute) {
			out.LogError = logRes.LastError
			out.LogErrorCode = logRes.ErrorCode
			out.LogErrorKind = logRes.ErrorKind
			out.LogErrorReason = logRes.ErrorReason
			out.LogErrorSig = filepath.Base(logRes.LogPath) + "|" + logRes.ErrorCode
		}
	}
	if logRes != nil {
		if logRes.PlaceID != "" && out.PlaceID == "" {
			out.PlaceID = logRes.PlaceID
		}
		if logRes.ServerJobID != "" && out.ServerJobID == "" {
			out.ServerJobID = logRes.ServerJobID
		}
	}

	// Resolve real Game Name from PlaceID cache when LastLocation is empty or generic ("Playing"),
	// unless Roblox Presence API explicitly confirmed the account is offline (PresenceType == 0) with no error.
	confirmedOfflineNoErr := out.PresenceUpdatedAt != "" && out.PresenceType == 0 && out.LogError == ""
	if confirmedOfflineNoErr {
		out.LastLocation = ""
		out.GameName = ""
	} else {
		if out.PlaceID != "" {
			if cachedName := m.placeNameCache[out.PlaceID]; cachedName != "" {
				if isGenericLocation(out.LastLocation) {
					out.LastLocation = cachedName
				}
				out.GameName = cachedName
			}
		}
		if out.GameName == "" && !isGenericLocation(out.LastLocation) {
			out.GameName = out.LastLocation
		}
	}

	return &out
}

// ClearAccountLogCache removes cached log & Lua error entries for an account (used on cookie replace or fresh relaunch).
func (m *Manager) ClearAccountLogCache(username string, userID int64, pid uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if pid > 0 {
		delete(m.logByPID, pid)
	}
	if userID > 0 {
		delete(m.logByUserID, userID)
		if t := m.byUserID[userID]; t != nil {
			t.luaErrAt = time.Time{}
			t.luaErrLabel = ""
			t.luaErrCode = ""
			t.luaErrKind = ""
			t.luaErrReason = ""
			t.luaErrSig = ""
			t.LogError = ""
			t.LogErrorCode = ""
			t.LogErrorKind = ""
			t.LogErrorReason = ""
			t.LogErrorSig = ""
		}
	}
	if key := strings.ToLower(strings.TrimSpace(username)); key != "" {
		delete(m.logByUsername, key)
		if t := m.byUser[key]; t != nil {
			t.luaErrAt = time.Time{}
			t.luaErrLabel = ""
			t.luaErrCode = ""
			t.luaErrKind = ""
			t.luaErrReason = ""
			t.luaErrSig = ""
			t.LogError = ""
			t.LogErrorCode = ""
			t.LogErrorKind = ""
			t.LogErrorReason = ""
			t.LogErrorSig = ""
		}
	}
}

// GetRawLogTail returns the sanitized last maxLines lines from the matched Roblox log file for a PID or account.
func (m *Manager) GetRawLogTail(username string, userID int64, pid uint32, maxLines int) (string, []string) {
	if maxLines <= 0 || maxLines > 150 {
		maxLines = 60
	}
	m.mu.RLock()
	var lr *LogScanResult
	if pid > 0 {
		lr = m.logByPID[pid]
	}
	if lr == nil && userID > 0 {
		lr = m.logByUserID[userID]
	}
	if lr == nil && strings.TrimSpace(username) != "" {
		lr = m.logByUsername[strings.ToLower(strings.TrimSpace(username))]
	}
	var logPath string
	if lr != nil {
		logPath = lr.LogPath
	}
	m.mu.RUnlock()

	if logPath == "" {
		return "", nil
	}
	raw := readHeadAndTail(logPath, 0, 32*1024)
	if raw == "" {
		return filepath.Base(logPath), nil
	}
	rawLines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []string
	for _, ln := range rawLines {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			continue
		}
		out = append(out, optimizer.SanitizeLogMessage(trimmed))
	}
	if len(out) > maxLines {
		out = out[len(out)-maxLines:]
	}
	return filepath.Base(logPath), out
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
	if key := strings.ToLower(strings.TrimSpace(username)); key != "" {
		if lr := m.logByUsername[key]; lr != nil && lr.PID != 0 && !usedPIDs[lr.PID] {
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
		Quest:         getStr("quest", "currentquest", "current_quest", "task"),
		Activity:      getStr("activity", "statustext", "state", "action"),
		ExpPerHour:    getFloat("expperhour", "exp_per_hour", "xpperhour", "xp_per_hour"),
		QuestsDone:    getInt("questsdone", "quests_done", "completedquests"),
		BoostTickets:  getStr("boosttickets", "boost_tickets", "boosts"),
		CapsulePoints: getStr("capsulepoints", "capsule_points", "capsule"),
	}

	hasMetric := p.Description != "" || p.Currency != nil || p.Level != nil || p.FPS != nil || p.Quest != "" || p.Activity != "" || p.ExpPerHour != nil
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
	var placesToResolve []string
	m.mu.Lock()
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
			t.GameName = ""
			t.PlaceID = ""
			t.ServerJobID = ""
		} else {
			if up.LastLocation != "" {
				if !isGenericLocation(up.LastLocation) || isGenericLocation(t.LastLocation) {
					t.LastLocation = up.LastLocation
				}
				if !isGenericLocation(up.LastLocation) {
					t.GameName = up.LastLocation
				}
			}
			if up.PlaceID != nil && *up.PlaceID > 0 {
				pidStr := strconv.FormatInt(*up.PlaceID, 10)
				t.PlaceID = pidStr
				if !isGenericLocation(up.LastLocation) {
					m.placeNameCache[pidStr] = up.LastLocation
				} else if m.placeNameCache[pidStr] == "" {
					placesToResolve = append(placesToResolve, pidStr)
				}
			}
			if up.GameID != "" {
				t.ServerJobID = up.GameID
			}
		}
	}
	m.mu.Unlock()

	for _, pidStr := range placesToResolve {
		m.resolvePlaceNameAsync(pidStr)
	}
}

// pollSelfPresenceForMissingLocations queries Roblox Presence API using an account's own cookie
// when batch presence returned InGame without a visible game title (common for Volt / non-friend accounts).
func (m *Manager) pollSelfPresenceForMissingLocations(userIDs []int64) {
	m.mu.RLock()
	lookup := m.cookieLookup
	inCooldown := time.Now().Before(m.rateLimitUntil)
	if lookup == nil || inCooldown {
		m.mu.RUnlock()
		return
	}
	now := time.Now()
	var targets []int64
	for _, uid := range userIDs {
		if uid <= 0 {
			continue
		}
		t := m.byUserID[uid]
		if t == nil || t.PresenceType != 2 {
			continue
		}
		if !isGenericLocation(t.LastLocation) || (t.PlaceID != "" && m.placeNameCache[t.PlaceID] != "") {
			continue
		}
		if last, ok := m.selfPollAt[uid]; ok && now.Sub(last) < 90*time.Second {
			continue
		}
		targets = append(targets, uid)
		if len(targets) >= 6 {
			break
		}
	}
	m.mu.RUnlock()

	for _, uid := range targets {
		m.mu.Lock()
		m.selfPollAt[uid] = time.Now()
		m.mu.Unlock()

		cookie := lookup(uid)
		if cookie == "" {
			continue
		}
		m.pollPresenceBatch([]int64{uid}, cookie)
	}
}

// resolvePlaceNameAsync fetches and caches the human-readable Roblox Experience title for a PlaceID.
func (m *Manager) resolvePlaceNameAsync(placeID string) {
	placeID = strings.TrimSpace(placeID)
	if placeID == "" {
		return
	}
	m.mu.Lock()
	if m.placeNameCache[placeID] != "" {
		m.mu.Unlock()
		return
	}
	if last, ok := m.placeFetchAt[placeID]; ok && time.Since(last) < 5*time.Minute {
		m.mu.Unlock()
		return
	}
	m.placeFetchAt[placeID] = time.Now()
	uniTpl := m.universeAPIURL
	gamesTpl := m.gamesAPIURL
	detailsTpl := m.placeDetailsAPIURL
	m.mu.Unlock()

	go func() {
		name := m.fetchPlaceName(placeID, uniTpl, gamesTpl, detailsTpl)
		if name == "" {
			return
		}
		m.mu.Lock()
		m.placeNameCache[placeID] = name
		m.mu.Unlock()
		m.savePlaceCacheSnapshot()
	}()
}

func (m *Manager) fetchPlaceName(placeID, uniTpl, gamesTpl, detailsTpl string) string {
	uniURL := fmt.Sprintf(uniTpl, placeID)
	if resp, err := m.http.Get(uniURL); err == nil {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var uniResp struct {
				UniverseID int64 `json:"universeId"`
			}
			if json.Unmarshal(raw, &uniResp) == nil && uniResp.UniverseID > 0 {
				gameURL := fmt.Sprintf(gamesTpl, uniResp.UniverseID)
				if resp2, err2 := m.http.Get(gameURL); err2 == nil {
					raw2, _ := io.ReadAll(io.LimitReader(resp2.Body, 64*1024))
					resp2.Body.Close()
					if resp2.StatusCode == http.StatusOK {
						var gameResp struct {
							Data []struct {
								Name string `json:"name"`
							} `json:"data"`
						}
						if json.Unmarshal(raw2, &gameResp) == nil && len(gameResp.Data) > 0 {
							if nm := strings.TrimSpace(gameResp.Data[0].Name); nm != "" {
								return nm
							}
						}
					}
				}
			}
		}
	}

	// Fallback: multiget-place-details
	if detailsTpl != "" {
		detURL := fmt.Sprintf(detailsTpl, placeID)
		if resp3, err3 := m.http.Get(detURL); err3 == nil {
			raw3, _ := io.ReadAll(io.LimitReader(resp3.Body, 64*1024))
			resp3.Body.Close()
			if resp3.StatusCode == http.StatusOK {
				var det []struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(raw3, &det) == nil && len(det) > 0 {
					return strings.TrimSpace(det[0].Name)
				}
			}
		}
	}
	return ""
}

var (
	reLogJoin        = regexp.MustCompile(`Joining game '([0-9a-fA-F\-]{36})'\s+place\s+(\d{4,20})`)
	reLogPlaceOnly   = regexp.MustCompile(`(?i)(?:"placeId"\s*:\s*|placeid\s*[=:]\s*)(\d{5,20})`)
	reLogUserID      = regexp.MustCompile(`(?i)(?:authenticatedUserId|user_?id)["']?\s*(?:[:=]|%3D)\s*["']?(\d{5,15})`)
	reLogUsername    = regexp.MustCompile(`(?i)"(?:userName|username)"\s*:\s*"([A-Za-z0-9_]{3,24})"`)
	reLogErrorCode   = regexp.MustCompile(`(?i)(?:Error\s*Code\s*[:=]|ErrorPrompt[^\r\n]*?\bcode\s*[:=]|GuiService[^\r\n]*?errorCode\s*[:=]|\[FLog::Error\][^\r\n]*?ErrorCode\s*[:=]|รหัสข้อผิดพลาด\s*[:=])\s*(600|601|602|266|267|268|272|273|274|277|278|279|291|292|403|524|529|773)\b`)
	reLogBan600Any   = regexp.MustCompile(`(?i)\b(?:errorCode|Error\s*Code|returnCode|joinError)\s*[:=]\s*"?(600|601|602)\b`)
	reLogGameJoinBan = regexp.MustCompile(`(?i)(?:"status"\s*:\s*12\b[^\r\n]{0,220}(?:ban|moderat|cheat)|(?:GameJoin|JoinError|JoinScript)[^\r\n]{0,220}(?:"status"\s*:\s*12\b|\b(?:errorCode|returnCode|joinError)\s*[:=]\s*60[012]\b|you were banned|banned (?:by|from) this experience|moderation message))`)
	reLogCode600Tok  = regexp.MustCompile(`(?i)(?:error\s*code\s*[:=]?\s*60[012]\b|\(60[012]\)|\bcode\s*[:=]?\s*60[012]\b)`)
	reLogFLogDisc    = regexp.MustCompile(`(?i)\[FLog::Network\]\s*(?:Client has been disconnected with reason|Lost connection with reason)\s*:\s*([^\r\n]+)`)
	reLogFsmErr      = regexp.MustCompile(`(?i)Session Transition FSM:\s*Error Occurred`)
	reLogBanPhrase   = regexp.MustCompile(`(?i)(You were banned (?:by|from) this experience|banned (?:by|from) this experience|avoid an enforcement action|Account Deleted|คุณถูกแบนโดยประสบการณ์นี้)`)
	reLogModMsg      = regexp.MustCompile(`(?i)Moderation message\s*:\s*([^\r\n(]{2,100})`)
	reLogKickPhrase  = regexp.MustCompile(`(?i)(You were kicked from this (?:game|experience)|Same account launched (?:game|experience))`)
	reLogDiscPhrase  = regexp.MustCompile(`(?i)(Lost connection to the game server|Please check your internet connection and try again|Disconnected from game|Failed to connect to the Game)`)
	reLogErrorDetail = regexp.MustCompile(`(?i)(?:KickMessage|ErrorMessage|message|reason)\s*[:=]\s*"?([^"\r\n]{4,100})`)
	reLogFileTS      = regexp.MustCompile(`_(\d{8}T\d{6}Z)_`)
)

func classifyErrorCode(code string) (kind string, label string, defaultReason string) {
	switch code {
	case "600", "601", "602":
		return "banned", fmt.Sprintf("BANNED (%s)", code), "Banned oleh Experience / Moderator"
	case "267":
		return "kicked", "KICKED (267)", "Di-kick oleh game / moderator"
	case "268":
		return "kicked", "KICKED (268)", "Unexpected client behavior"
	case "273":
		return "kicked", "DUPLICATE (273)", "Akun dibuka di perangkat lain"
	case "291":
		return "kicked", "KICKED (291)", "Player dihapus dari server"
	case "403":
		return "reconnect", "AUTH ERR (403)", "Gagal autentikasi Roblox (Error 403 — coba ulang otomatis)"
	case "524":
		return "kicked", "NO ACCESS (524)", "Tidak diizinkan masuk server"
	case "277":
		return "reconnect", "RECONNECT (277)", "Koneksi ke server terputus"
	case "278":
		return "reconnect", "IDLE DC (278)", "Disconnect AFK 20 menit"
	case "279":
		return "reconnect", "FAILED JOIN (279)", "Gagal terhubung ke server"
	case "266", "272", "274", "292":
		return "reconnect", fmt.Sprintf("RECONNECT (%s)", code), "Disconnect dari server"
	case "529":
		return "reconnect", "ROBLOX DOWN (529)", "Server Roblox gangguan (529)"
	case "773":
		return "reconnect", "TELEPORT ERR (773)", "Gagal teleport ke place"
	default:
		return "reconnect", fmt.Sprintf("ERROR %s", code), "Disconnect / error klien"
	}
}

func classifyDisconnectReasonText(reason string) (code, kind, label, cleanReason string) {
	cleanReason = strings.TrimSpace(reason)
	if len(cleanReason) > 120 {
		cleanReason = cleanReason[:120]
	}
	low := strings.ToLower(cleanReason)
	switch {
	case strings.Contains(low, "banned") || strings.Contains(low, "enforcement action") || strings.Contains(low, "moderation message") || reLogCode600Tok.MatchString(cleanReason) || strings.Contains(low, "คุณถูกแบน"):
		if mm := reLogModMsg.FindStringSubmatch(cleanReason); len(mm) >= 2 {
			cleanReason = strings.TrimSpace(mm[1])
		} else if strings.Contains(low, "enforcement action") {
			cleanReason = "Enforcement Ban (Alt / Hindari Ban)"
		}
		return "600", "banned", "BANNED (600)", cleanReason
	case strings.Contains(low, "same account"):
		return "273", "kicked", "DUPLICATE (273)", cleanReason
	case strings.Contains(low, "kicked") || strings.Contains(low, "267"):
		return "267", "kicked", "KICKED (267)", cleanReason
	case strings.Contains(low, "idle") || strings.Contains(low, "278"):
		return "278", "reconnect", "IDLE DC (278)", cleanReason
	case strings.Contains(low, "279") || strings.Contains(low, "failed to connect"):
		return "279", "reconnect", "FAILED JOIN (279)", cleanReason
	default:
		return "277", "reconnect", "DISCONNECTED", cleanReason
	}
}

// parseRobloxLogContent extracts UserID, Username, latest PlaceID/JobID, and chronologically
// latest Ban (600) / Kick / Reconnect error from combined head+tail Roblox log content.
func parseRobloxLogContent(content string) *LogScanResult {
	res := &LogScanResult{}
	if content == "" {
		return res
	}

	if matches := reLogUserID.FindAllStringSubmatch(content, -1); len(matches) > 0 {
		if uid, err := strconv.ParseInt(matches[len(matches)-1][1], 10, 64); err == nil && uid > 0 {
			res.UserID = uid
		}
	}
	if matches := reLogUsername.FindAllStringSubmatch(content, -1); len(matches) > 0 {
		res.Username = matches[len(matches)-1][1]
	}

	lastJoinIdx := -1
	if idxs := reLogJoin.FindAllStringSubmatchIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		lastJoinIdx = last[0]
		res.ServerJobID = content[last[2]:last[3]]
		res.PlaceID = content[last[4]:last[5]]
	} else if matches := reLogPlaceOnly.FindAllStringSubmatch(content, -1); len(matches) > 0 {
		res.PlaceID = matches[len(matches)-1][1]
	}

	// Track chronologically latest error across exact Roblox FLog lines, error codes & phrases
	lastErrIdx := -1
	var errCode, errKind, errLabel, errReason string

	if idxs := reLogFLogDisc.FindAllStringSubmatchIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		lastErrIdx = last[0]
		rawReason := content[last[2]:last[3]]
		errCode, errKind, errLabel, errReason = classifyDisconnectReasonText(rawReason)
	}
	if idxs := reLogErrorCode.FindAllStringSubmatchIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		if last[0] >= lastErrIdx {
			lastErrIdx = last[0]
			errCode = content[last[2]:last[3]]
			errKind, errLabel, errReason = classifyErrorCode(errCode)
		}
	}
	if idxs := reLogBan600Any.FindAllStringSubmatchIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		if last[0] > lastJoinIdx && (last[0] >= lastErrIdx || (lastErrIdx-last[0] <= 512 && errKind != "banned")) {
			if last[0] > lastErrIdx {
				lastErrIdx = last[0]
			}
			errCode = content[last[2]:last[3]]
			errKind, errLabel, errReason = classifyErrorCode(errCode)
		}
	}
	if idxs := reLogGameJoinBan.FindAllStringIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		if last[0] > lastJoinIdx && (last[0] >= lastErrIdx || (lastErrIdx-last[0] <= 512 && errKind != "banned")) {
			if last[0] > lastErrIdx {
				lastErrIdx = last[0]
			}
			errCode = "600"
			errKind, errLabel, errReason = classifyErrorCode("600")
			matched := strings.ToLower(content[last[0]:last[1]])
			if strings.Contains(matched, "cheat") {
				errReason = "CHEATING (Join Error 600)"
			}
		}
	}
	if idxs := reLogBanPhrase.FindAllStringSubmatchIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		if last[0] > lastJoinIdx && (last[0] >= lastErrIdx || (lastErrIdx-last[0] <= 512 && errKind != "banned")) {
			if last[0] > lastErrIdx {
				lastErrIdx = last[0]
			}
			errCode = "600"
			errKind, errLabel, errReason = classifyErrorCode("600")
			matched := strings.ToLower(content[last[2]:last[3]])
			if strings.Contains(matched, "enforcement") {
				errReason = "Enforcement Ban (Alt / Hindari Ban)"
			}
		}
	}
	if idxs := reLogKickPhrase.FindAllStringSubmatchIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		if last[0] > lastErrIdx {
			lastErrIdx = last[0]
			matched := strings.ToLower(content[last[2]:last[3]])
			if strings.Contains(matched, "same account") {
				errCode = "273"
			} else {
				errCode = "267"
			}
			errKind, errLabel, errReason = classifyErrorCode(errCode)
		}
	}
	if idxs := reLogDiscPhrase.FindAllStringSubmatchIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		if last[0] > lastErrIdx {
			lastErrIdx = last[0]
			errCode = "277"
			errKind, errLabel, errReason = classifyErrorCode("277")
		}
	}
	if idxs := reLogFsmErr.FindAllStringIndex(content, -1); len(idxs) > 0 {
		last := idxs[len(idxs)-1]
		// Only use generic FSM error if no more specific ban/kick/network reason was logged nearby
		if lastErrIdx < 0 || last[0] > lastErrIdx+512 {
			lastErrIdx = last[0]
			errCode = "277"
			errKind = "reconnect"
			errLabel = "DISCONNECTED"
			errReason = "Sesi game terputus / Join Error"
		}
	}

	// Only report error if it happened AFTER the most recent "Joining game" event!
	if lastErrIdx >= 0 && lastErrIdx > lastJoinIdx {
		winStart := lastErrIdx - 160
		if winStart < 0 {
			winStart = 0
		}
		winEnd := lastErrIdx + 280
		if winEnd > len(content) {
			winEnd = len(content)
		}
		snippet := content[winStart:winEnd]
		if mm := reLogModMsg.FindStringSubmatch(snippet); len(mm) >= 2 {
			if det := strings.TrimSpace(mm[1]); det != "" {
				errReason = det
			}
		} else if strings.Contains(strings.ToLower(snippet), "enforcement action") {
			errReason = "Enforcement Ban (Alt / Hindari Ban)"
		} else if errReason == "" || errKind == "kicked" {
			if dm := reLogErrorDetail.FindStringSubmatch(snippet); len(dm) >= 2 {
				detail := strings.TrimSpace(dm[1])
				if detail != "" && !strings.Contains(strings.ToLower(detail), "roblosecurity") {
					errReason = detail
				}
			}
		}
		res.LastError = errLabel
		res.ErrorCode = errCode
		res.ErrorKind = errKind
		res.ErrorReason = errReason
	}

	return res
}

type robloxLogFile struct {
	name    string
	path    string
	mod     time.Time
	startTS time.Time
	hasTS   bool
	pid     uint32
}

// parseRobloxLogTimestamp parses UTC creation time from Roblox log filenames like
// "0.715.0.7150610_20261226T121530Z_Player_3A9F2_last.log".
func parseRobloxLogTimestamp(name string) (time.Time, bool) {
	m := reLogFileTS.FindStringSubmatch(name)
	if len(m) < 2 {
		return time.Time{}, false
	}
	t, err := time.Parse("20060102T150405Z", m[1])
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

// matchPIDsToLogFiles performs deterministic 1-to-1 greedy closest-timestamp matching
// between active Roblox process creation times and Roblox log filename UTC timestamps.
func matchPIDsToLogFiles(activePIDs []uint32, pidStart map[uint32]time.Time, files []robloxLogFile) {
	type pair struct {
		pid     uint32
		fileIdx int
		diff    time.Duration
	}
	var candidates []pair
	for _, pid := range activePIDs {
		pStart, ok := pidStart[pid]
		if !ok || pStart.IsZero() {
			continue
		}
		pUTC := pStart.UTC()
		for i := range files {
			if !files[i].hasTS {
				continue
			}
			// Roblox creates the log file shortly after process launch (typically 0..10s).
			// Allow small clock/rounding slack [-5s, +25s].
			delta := files[i].startTS.Sub(pUTC)
			if delta < -5*time.Second || delta > 25*time.Second {
				continue
			}
			absDiff := delta
			if absDiff < 0 {
				absDiff = -absDiff
			}
			candidates = append(candidates, pair{pid: pid, fileIdx: i, diff: absDiff})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].diff != candidates[j].diff {
			return candidates[i].diff < candidates[j].diff
		}
		return candidates[i].fileIdx < candidates[j].fileIdx
	})
	usedPID := make(map[uint32]bool, len(activePIDs))
	usedFile := make(map[int]bool, len(files))
	for _, c := range candidates {
		if usedPID[c.pid] || usedFile[c.fileIdx] {
			continue
		}
		files[c.fileIdx].pid = c.pid
		usedPID[c.pid] = true
		usedFile[c.fileIdx] = true
	}
}

// ScanRobloxLogs reads recent %LOCALAPPDATA%\Roblox\logs files (Head 64KB + Tail 64KB)
// to detect UserID, Username, Place/JobId, and Ban 600 / Kick / Reconnect errors.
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

	pidSet := make(map[uint32]bool, len(activePIDs))
	pidStart := make(map[uint32]time.Time, len(activePIDs))
	for _, p := range activePIDs {
		if p == 0 {
			continue
		}
		pidSet[p] = true
		if ts, ok := winapi.GetProcessCreationTime(p); ok {
			pidStart[p] = ts
		}
	}

	var recent []robloxLogFile
	cutoff := time.Now().Add(-6 * time.Hour)
	for _, ent := range entries {
		name := ent.Name()
		lowName := strings.ToLower(name)
		if ent.IsDir() || !strings.HasSuffix(lowName, ".log") {
			continue
		}
		if strings.Contains(lowName, "_studio_") || strings.Contains(lowName, "installer") {
			continue
		}
		info, err := ent.Info()
		if err != nil || info.ModTime().Before(cutoff) {
			continue
		}
		startTS, hasTS := parseRobloxLogTimestamp(name)
		recent = append(recent, robloxLogFile{
			name:    name,
			path:    filepath.Join(logDir, name),
			mod:     info.ModTime(),
			startTS: startTS,
			hasTS:   hasTS,
		})
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].mod.After(recent[j].mod) })
	if len(recent) > 80 {
		recent = recent[:80]
	}

	matchPIDsToLogFiles(activePIDs, pidStart, recent)

	var placesToResolve []string
	m.mu.Lock()
	// Prune dead PIDs from logByPID so recycled PIDs never inherit stale logs
	for p := range m.logByPID {
		if !pidSet[p] {
			delete(m.logByPID, p)
		}
	}
	for _, lf := range recent {
		content := readHeadAndTail(lf.path, 64*1024, 64*1024)
		if content == "" {
			continue
		}
		res := parseRobloxLogContent(content)
		res.PID = lf.pid
		res.LogPath = lf.path
		res.UpdatedAt = lf.mod

		if res.PlaceID != "" && m.placeNameCache[res.PlaceID] == "" {
			placesToResolve = append(placesToResolve, res.PlaceID)
		}
		if lf.pid != 0 {
			m.logByPID[lf.pid] = res
		}
		if res.UserID > 0 {
			if prev := m.logByUserID[res.UserID]; prev == nil || res.UpdatedAt.After(prev.UpdatedAt) {
				m.logByUserID[res.UserID] = res
			}
		}
		if res.Username != "" {
			uKey := strings.ToLower(res.Username)
			if prev := m.logByUsername[uKey]; prev == nil || res.UpdatedAt.After(prev.UpdatedAt) {
				m.logByUsername[uKey] = res
			}
		}
	}
	m.mu.Unlock()

	for _, pidStr := range placesToResolve {
		m.resolvePlaceNameAsync(pidStr)
	}
}

// readHeadAndTail reads up to headBytes from the start (for startup UserID & initial PlaceID)
// plus tailBytes from the end (for latest server hop & disconnect/ban errors) of a log file.
func readHeadAndTail(path string, headBytes, tailBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return ""
	}
	if st.Size() <= headBytes+tailBytes {
		buf := make([]byte, st.Size())
		n, _ := f.ReadAt(buf, 0)
		return string(buf[:n])
	}
	headBuf := make([]byte, headBytes)
	hn, _ := f.ReadAt(headBuf, 0)
	tailBuf := make([]byte, tailBytes)
	tn, _ := f.ReadAt(tailBuf, st.Size()-tailBytes)
	return string(headBuf[:hn]) + "\n" + string(tailBuf[:tn])
}
