package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/notify"
	"roscale64/internal/optimizer"
	"roscale64/internal/telemetry"
	"roscale64/internal/vaultcrypto"
	"roscale64/internal/winapi"
)

const robloxUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

type AccountRecord struct {
	ID                string `json:"id"`
	Username          string `json:"username"`
	DisplayName       string `json:"displayName,omitempty"`
	UserID            int64  `json:"userId,omitempty"`
	Group             string `json:"group,omitempty"`
	Note              string `json:"note,omitempty"`
	CookiePlain       string `json:"cookiePlain,omitempty"` // Stored ONLY inside AES-256-GCM encrypted vault.enc.json
	CookieEnc         string `json:"cookieEnc,omitempty"`   // Legacy v2.4 DPAPI field (migrated on first setup)
	CookieHash        string `json:"cookieHash"`
	BaseStatus        string `json:"baseStatus"` // "active", "warning", "dead", "unchecked"
	LastKnownGameName string `json:"lastKnownGameName,omitempty"`
	LastKnownPlaceID  string `json:"lastKnownPlaceId,omitempty"`
	LastChecked       string `json:"lastChecked,omitempty"`
	LastError         string `json:"lastError,omitempty"`
	AddedAt           string `json:"addedAt"`
}

// CloudSyncAccount carries decrypted cookie strictly in RAM for immediate AES-256-GCM encryption on opt-in VPS -> Cloud sync.
type CloudSyncAccount struct {
	Username   string `json:"username"`
	UserID     int64  `json:"userId,omitempty"`
	Cookie     string `json:"cookie"`
	GameName   string `json:"gameName,omitempty"`
	PlaceID    string `json:"placeId,omitempty"`
	Source     string `json:"source"` // "active" | "quarantine"
	Reason     string `json:"reason,omitempty"`
}

// QuarantineRecord preserves replaced/banned/dead accounts inside the encrypted local vault so they are never permanently lost.
type QuarantineRecord struct {
	ID            string `json:"id"`
	OriginalID    string `json:"originalId,omitempty"`
	Username      string `json:"username"`
	DisplayName   string `json:"displayName,omitempty"`
	UserID        int64  `json:"userId,omitempty"`
	Group         string `json:"group,omitempty"`
	Note          string `json:"note,omitempty"`
	CookiePlain   string `json:"cookiePlain,omitempty"`
	Reason        string `json:"reason,omitempty"`
	GameName      string `json:"gameName,omitempty"`
	PlaceID       string `json:"placeId,omitempty"`
	QuarantinedAt string `json:"quarantinedAt"`
}

// ReplaceCookieResult returns non-sensitive metadata about the archived previous account after ReplaceCookieWithOptions.
type ReplaceCookieResult struct {
	OldUsername string
	OldUserID   int64
	OldPlaceID  string
	OldPID      uint32
	OldReason   string
	Quarantined bool
}

type banStrikeState struct {
	Strikes        int
	LastLogSig     string
	LastReason     string
	LastErrorLabel string
	LastErrorCode  string
	LastPlaceID    string
	BanScope       string // "game" | "roblox" (verified via Roblox users API + auth check on 3/3)
	ScopeChecked   bool
	ScopeRetries   int
	ScopeNextRetry time.Time
	NextVerifyAt   time.Time
	VerifiedCount  int
	UpdatedAt      time.Time
}

// AccountView combines stored account info with live Roblox process & game telemetry.
type AccountView struct {
	ID           string                      `json:"id"`
	Username     string                      `json:"username"`
	DisplayName  string                      `json:"displayName,omitempty"`
	UserID       int64                       `json:"userId,omitempty"`
	Group        string                      `json:"group,omitempty"`
	Note         string                      `json:"note,omitempty"`
	Status       string                      `json:"status"` // "active", "running", "sleep", "suspect_ban", "banned", "warning", "dead"
	StatusLabel  string                      `json:"statusLabel"`
	LaunchSource string                      `json:"launchSource,omitempty"` // "HLM" or "Volt"
	BanStrikes   int                         `json:"banStrikes,omitempty"`   // 1..3 consecutive ban detections across distinct sessions
	BanConfirmed bool                        `json:"banConfirmed,omitempty"` // true once Strikes >= 3 (Confirmed Banned 3/3)
	BanScope     string                      `json:"banScope,omitempty"`     // "game" | "roblox" (v6.0 API-verified)
	LastChecked  string                      `json:"lastChecked,omitempty"`
	LastError    string                      `json:"lastError,omitempty"`
	PID          uint32                      `json:"pid,omitempty"`
	WorkingMB    float64                     `json:"workingMB,omitempty"`
	PrivateMB    float64                     `json:"privateMB,omitempty"`
	Width        int32                       `json:"width,omitempty"`
	Height       int32                       `json:"height,omitempty"`
	CpuCapped    bool                        `json:"cpuCapped,omitempty"`
	CpuCapPct    int                         `json:"cpuCapPct,omitempty"`
	EcoQoS       bool                        `json:"ecoQos,omitempty"`
	Minimized    bool                        `json:"minimized,omitempty"`
	Hung         bool                        `json:"hung,omitempty"`
	UptimeSec    int64                       `json:"uptimeSec,omitempty"`
	Telemetry    *telemetry.AccountTelemetry `json:"telemetry,omitempty"`
}

type SummaryCounts struct {
	Total      int `json:"total"`
	Active     int `json:"active"`
	Running    int `json:"running"`
	Sleep      int `json:"sleep"`
	Warning    int `json:"warning"`
	SuspectBan int `json:"suspectBan,omitempty"`
	Banned     int `json:"banned"`
	Dead       int `json:"dead"`
}

type DirectWaveStatus struct {
	Running        bool     `json:"running"`
	Total          int      `json:"total"`
	Completed      int      `json:"completed"`
	Failed         int      `json:"failed"`
	CurrentAccount string   `json:"currentAccount"`
	Phase          string   `json:"phase"`
	LastError      string   `json:"lastError,omitempty"`
	LaunchedIDs    []string `json:"launchedIds"`
}

type CheckStatus struct {
	Running bool   `json:"running"`
	Total   int    `json:"total"`
	Done    int    `json:"done"`
	Valid   int    `json:"valid"`
	Dead    int    `json:"dead"`
	Phase   string `json:"phase"`
}

type runtimeBinding struct {
	PID         uint32    `json:"pid"`
	LaunchedAt  time.Time `json:"launchedAt"`
	PlaceID     string    `json:"placeId,omitempty"`
	JobID       string    `json:"jobId,omitempty"`
	PrivateCode string    `json:"privateCode,omitempty"`
	Source      string    `json:"source,omitempty"` // "HLM" or "Volt"
}

type Vault struct {
	path       string // Legacy v2.4 DPAPI accounts-vault.json
	encPath    string // v2.5+ AES-256-GCM encrypted vault.enc.json
	bindPath   string
	groupsPath string // Legacy v2.4 account-groups.json
	store      *config.Store
	engine     *optimizer.Engine
	holder     *mutex.Holder
	tele       *telemetry.Manager
	notifier   *notify.Notifier
	http       *http.Client

	mu                    sync.Mutex
	isPortable            bool
	cryptoSess            *vaultcrypto.DerivedSession
	failedAttempts        int
	backoffUntil          time.Time
	lastActivity          time.Time
	records               []AccountRecord
	groups                []GroupRecord
	quarantine            []QuarantineRecord
	bindings              map[string]*runtimeBinding // accountID -> bound PID + persistent rejoin target
	lastTargets           map[string]DirectWaveRequest
	banStrikes            map[string]*banStrikeState // accountID -> 1/3 -> 2/3 -> 3/3 strike state
	disconnectedAt        map[string]time.Time
	stuckSince            map[string]time.Time
	rateZeroSince         map[string]time.Time
	lastRateCurr          map[string]float64
	rejoinHistory         map[string][]time.Time
	lastRejoinAt          map[string]time.Time
	lastGlobalRejoinAt    time.Time
	nextGlobalRejoinAfter time.Time
	lastScheduledCheck    time.Time
	lastAutoCleanCache    time.Time
	gameMetaDirty         bool
	lastGameMetaSave      time.Time
	adaptive403ExtraSec   int
	adaptive403Remaining  int
	rejoinStopCh          chan struct{}

	waveMu     sync.Mutex
	wave       DirectWaveStatus
	waveCancel context.CancelFunc

	checkMu sync.Mutex
	checkSt CheckStatus

	// Overridable endpoints & Anti-403 hooks for unit tests
	authCheckURL         string
	authTicketURL        string
	robloxLocalAppData   string
	findErrorDialogsFn   func() []winapi.RobloxErrorDialog
	dismissErrorDialogFn func(winapi.RobloxErrorDialog) error
	authRetryBackoffs    []time.Duration
	launchRetryBackoffs  []time.Duration
	authWatchDuration    time.Duration
}

func NewVault(appDir string, store *config.Store, engine *optimizer.Engine, holder *mutex.Holder) *Vault {
	v := &Vault{
		path:                 filepath.Join(appDir, "accounts-vault.json"),
		encPath:              filepath.Join(appDir, "vault.enc.json"),
		bindPath:             filepath.Join(appDir, "runtime-bindings.json"),
		groupsPath:           filepath.Join(appDir, "account-groups.json"),
		store:                store,
		engine:               engine,
		holder:               holder,
		http:                 &http.Client{Timeout: 12 * time.Second},
		bindings:             make(map[string]*runtimeBinding),
		lastTargets:          make(map[string]DirectWaveRequest),
		banStrikes:           make(map[string]*banStrikeState),
		disconnectedAt:       make(map[string]time.Time),
		stuckSince:           make(map[string]time.Time),
		rateZeroSince:        make(map[string]time.Time),
		lastRateCurr:         make(map[string]float64),
		rejoinHistory:        make(map[string][]time.Time),
		lastRejoinAt:         make(map[string]time.Time),
		lastScheduledCheck:   time.Now(),
		rejoinStopCh:         make(chan struct{}),
		authCheckURL:         "https://users.roblox.com/v1/users/authenticated",
		authTicketURL:        "https://auth.roblox.com/v1/authentication-ticket",
		robloxLocalAppData:   os.Getenv("LOCALAPPDATA"),
		findErrorDialogsFn:   winapi.FindRobloxErrorDialogs,
		dismissErrorDialogFn: winapi.DismissAndTerminateDialog,
		authRetryBackoffs:    []time.Duration{1500 * time.Millisecond, 3000 * time.Millisecond},
		launchRetryBackoffs:  []time.Duration{4 * time.Second, 7 * time.Second},
		authWatchDuration:    4 * time.Second,
	}
	// Vault starts LOCKED until user enters local passcode via SetupPasscode() or Unlock().
	_ = v.loadBindings()
	return v
}

func (v *Vault) SetPortable(portable bool) {
	v.mu.Lock()
	v.isPortable = portable
	v.mu.Unlock()
}

func (v *Vault) SetNotifier(n *notify.Notifier) {
	v.mu.Lock()
	v.notifier = n
	v.mu.Unlock()
}

func (v *Vault) loadBindings() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	b, err := os.ReadFile(v.bindPath)
	if err != nil {
		return err
	}
	var loaded map[string]*runtimeBinding
	if err := json.Unmarshal(b, &loaded); err != nil {
		return err
	}
	if loaded != nil {
		v.bindings = loaded
		for accID, rb := range loaded {
			if rb != nil && strings.TrimSpace(rb.PlaceID) != "" {
				v.lastTargets[accID] = DirectWaveRequest{
					AccountIDs:  []string{accID},
					PlaceID:     rb.PlaceID,
					JobID:       rb.JobID,
					PrivateCode: rb.PrivateCode,
				}
			}
		}
	}
	return nil
}

func (v *Vault) saveBindingsLocked() {
	if v.bindPath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(v.bindPath), 0o755)
	if b, err := json.MarshalIndent(v.bindings, "", "  "); err == nil {
		_ = os.WriteFile(v.bindPath, b, 0o644)
	}
}

func (v *Vault) saveLocked() error {
	return v.saveEncryptedLocked()
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func hashCookie(c string) string {
	h := sha256.Sum256([]byte(c))
	return hex.EncodeToString(h[:12])
}

// NormalizeCookie extracts the clean .ROBLOSECURITY cookie value from raw input,
// ".ROBLOSECURITY=...", or "user:pass:_|WARNING:..." bulk line formats.
func NormalizeCookie(raw string) (cookie string, hintUser string) {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`)
	if s == "" {
		return "", ""
	}
	// Look for standard Roblox warning cookie marker first
	if idx := strings.Index(s, "_|WARNING:-DO-NOT-SHARE-THIS"); idx >= 0 {
		prefix := strings.TrimSpace(s[:idx])
		if prefix != "" && !strings.Contains(strings.ToLower(prefix), "roblosecurity") {
			parts := strings.Split(prefix, ":")
			if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
				hintUser = strings.TrimSpace(parts[0])
			}
		}
		tok := s[idx:]
		if semi := strings.IndexAny(tok, "; \t\r\n"); semi > 0 {
			tok = tok[:semi]
		}
		return strings.TrimSpace(tok), hintUser
	}
	// Strip .ROBLOSECURITY= if present
	lower := strings.ToLower(s)
	if idx := strings.Index(lower, ".roblosecurity="); idx >= 0 {
		tok := s[idx+len(".roblosecurity="):]
		if semi := strings.IndexAny(tok, "; \t\r\n"); semi > 0 {
			tok = tok[:semi]
		}
		return strings.TrimSpace(tok), ""
	}
	return s, ""
}

type ImportResult struct {
	Added      int      `json:"added"`
	Updated    int      `json:"updated"`
	Skipped    int      `json:"skipped"`
	Invalid    int      `json:"invalid"`
	AccountIDs []string `json:"accountIds,omitempty"`
	Messages   []string `json:"messages,omitempty"`
}

// ImportCookies imports one or many cookies (newline separated), validates them if verify=true, and stores encrypted via DPAPI.
func (v *Vault) ImportCookies(rawText string, defaultNote string, defaultGroup string, verify bool) ImportResult {
	lines := strings.Split(strings.ReplaceAll(rawText, "\r\n", "\n"), "\n")
	res := ImportResult{}
	var toVerify []string
	defaultGroup = strings.TrimSpace(defaultGroup)
	if defaultGroup != "" {
		v.mu.Lock()
		v.ensureGroupExistsLocked(defaultGroup)
		v.mu.Unlock()
	}

	dirty := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cookie, hintUser := NormalizeCookie(line)
		if len(cookie) < 40 {
			res.Invalid++
			continue
		}
		cHash := hashCookie(cookie)

		v.mu.Lock()
		if v.cryptoSess == nil {
			v.mu.Unlock()
			res.Messages = append(res.Messages, "brankas terkunci")
			return res
		}
		existingIdx := -1
		for i, r := range v.records {
			if r.CookieHash == cHash {
				existingIdx = i
				break
			}
		}
		if existingIdx >= 0 {
			v.records[existingIdx].CookiePlain = cookie
			v.records[existingIdx].CookieEnc = ""
			if defaultNote != "" {
				v.records[existingIdx].Note = defaultNote
			}
			if defaultGroup != "" {
				v.records[existingIdx].Group = defaultGroup
			}
			id := v.records[existingIdx].ID
			dirty = true
			v.mu.Unlock()
			res.Updated++
			res.AccountIDs = append(res.AccountIDs, id)
			toVerify = append(toVerify, id)
			continue
		}

		username := hintUser
		if username == "" {
			username = "Account-" + cHash[:6]
		}
		rec := AccountRecord{
			ID:          newID(),
			Username:    username,
			Group:       defaultGroup,
			Note:        defaultNote,
			CookiePlain: cookie,
			CookieHash:  cHash,
			BaseStatus:  "unchecked",
			AddedAt:     time.Now().Format("2006-01-02 15:04"),
		}
		v.records = append(v.records, rec)
		dirty = true
		v.mu.Unlock()
		res.Added++
		res.AccountIDs = append(res.AccountIDs, rec.ID)
		toVerify = append(toVerify, rec.ID)
	}

	if dirty {
		v.mu.Lock()
		saveErr := v.saveLocked()
		v.mu.Unlock()
		if saveErr != nil {
			res.Messages = append(res.Messages, "gagal menyimpan brankas: "+saveErr.Error())
			v.engine.Log("error", "KRITIS: Gagal menyimpan hasil impor cookie ke disk: %v", saveErr)
		} else if res.Added+res.Updated >= 3 {
			_, _ = v.CreateRollingBackup("after-import")
		}
	}

	if verify && len(toVerify) > 0 {
		v.CheckIDs(toVerify)
	}
	v.engine.Log("info", "Impor Cookie selesai: +%d baru, %d diperbarui, %d tidak valid.", res.Added, res.Updated, res.Invalid)
	return res
}

func (v *Vault) RemoveIDs(ids []string) int {
	if len(ids) == 0 {
		return 0
	}
	_, _ = v.CreateRollingBackup("before-remove")
	drop := make(map[string]bool, len(ids))
	for _, id := range ids {
		drop[id] = true
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	kept := make([]AccountRecord, 0, len(v.records))
	removed := 0
	for _, r := range v.records {
		if drop[r.ID] {
			delete(v.bindings, r.ID)
			delete(v.lastTargets, r.ID)
			removed++
			continue
		}
		kept = append(kept, r)
	}
	v.records = kept
	_ = v.saveLocked()
	if removed > 0 {
		v.engine.Log("warn", "%d akun dihapus dari brankas (backup otomatis tersimpan).", removed)
	}
	return removed
}

// RemoveDeadCookies backs up the vault and removes all accounts marked BaseStatus == "dead".
func (v *Vault) RemoveDeadCookies() int {
	v.mu.Lock()
	var deadIDs []string
	for _, r := range v.records {
		if r.BaseStatus == "dead" {
			deadIDs = append(deadIDs, r.ID)
		}
	}
	v.mu.Unlock()
	if len(deadIDs) == 0 {
		return 0
	}
	return v.RemoveIDs(deadIDs)
}

// RemoveDuplicateAccounts detects duplicate accounts (same UserID > 0 or same lowercase Username),
// creates a rolling backup first, and removes duplicates while keeping the healthiest/newest entry.
func (v *Vault) RemoveDuplicateAccounts() int {
	v.mu.Lock()
	seenUID := make(map[int64]int)
	seenUser := make(map[string]int)
	dropMap := make(map[string]bool)

	score := func(r AccountRecord) int {
		s := 0
		if r.BaseStatus == "active" {
			s += 3
		} else if r.BaseStatus != "dead" {
			s += 1
		}
		if r.UserID > 0 {
			s += 2
		}
		if r.Group != "" {
			s++
		}
		if r.Note != "" {
			s++
		}
		return s
	}

	for i, r := range v.records {
		if r.UserID > 0 {
			if prev, ok := seenUID[r.UserID]; ok {
				if score(r) > score(v.records[prev]) {
					dropMap[v.records[prev].ID] = true
					seenUID[r.UserID] = i
				} else {
					dropMap[r.ID] = true
				}
				continue
			}
			seenUID[r.UserID] = i
		}
		uKey := strings.ToLower(strings.TrimSpace(r.Username))
		if uKey != "" {
			if prev, ok := seenUser[uKey]; ok && !dropMap[v.records[prev].ID] {
				if score(r) > score(v.records[prev]) {
					dropMap[v.records[prev].ID] = true
					seenUser[uKey] = i
				} else {
					dropMap[r.ID] = true
				}
				continue
			}
			seenUser[uKey] = i
		}
	}
	var dropIDs []string
	for id := range dropMap {
		dropIDs = append(dropIDs, id)
	}
	v.mu.Unlock()

	if len(dropIDs) == 0 {
		return 0
	}
	return v.RemoveIDs(dropIDs)
}

func (v *Vault) UpdateNote(id, note string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := range v.records {
		if v.records[i].ID == id {
			v.records[i].Note = strings.TrimSpace(note)
			return v.saveLocked()
		}
	}
	return fmt.Errorf("akun tidak ditemukan")
}

// UpdateNotesBulk updates the note/label for multiple selected accounts at once.
func (v *Vault) UpdateNotesBulk(ids []string, note string) int {
	if len(ids) == 0 {
		return 0
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	trimmed := strings.TrimSpace(note)
	v.mu.Lock()
	defer v.mu.Unlock()
	updated := 0
	for i := range v.records {
		if want[v.records[i].ID] {
			v.records[i].Note = trimmed
			updated++
		}
	}
	if updated > 0 {
		_ = v.saveLocked()
	}
	return updated
}

// ReplaceCookie updates a single account's .ROBLOSECURITY cookie while preserving its Group, Note, and ID.
func (v *Vault) ReplaceCookie(id, rawCookie string, verify bool) error {
	_, err := v.ReplaceCookieWithOptions(id, rawCookie, verify, "Diganti manual")
	return err
}

// ReplaceCookieWithOptions archives the previous account into the encrypted local Quarantine list,
// closes any running Roblox process bound to this slot, replaces the cookie cleanly (resetting stale
// UserID/ban strikes/log cache), and optionally verifies the new cookie synchronously via Roblox API.
func (v *Vault) ReplaceCookieWithOptions(id, rawCookie string, verify bool, reason string) (ReplaceCookieResult, error) {
	var res ReplaceCookieResult
	cookie, hintUser := NormalizeCookie(rawCookie)
	if len(cookie) < 40 {
		return res, fmt.Errorf("format cookie .ROBLOSECURITY tidak valid / terlalu pendek")
	}
	_, _ = v.CreateRollingBackup("before-replace-cookie")

	v.mu.Lock()
	if v.cryptoSess == nil {
		v.mu.Unlock()
		return res, fmt.Errorf("brankas terkunci")
	}
	idx := -1
	for i := range v.records {
		if v.records[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		v.mu.Unlock()
		return res, fmt.Errorf("akun tidak ditemukan")
	}

	old := v.records[idx]
	res.OldUsername = old.Username
	res.OldUserID = old.UserID

	if b, ok := v.bindings[id]; ok {
		res.OldPID = b.PID
		res.OldPlaceID = b.PlaceID
		delete(v.bindings, id)
		v.saveBindingsLocked()
	}
	if res.OldPlaceID == "" {
		if lt, ok := v.lastTargets[id]; ok && lt.PlaceID != "" {
			res.OldPlaceID = lt.PlaceID
		}
	}
	if bs, ok := v.banStrikes[id]; ok {
		if res.OldPlaceID == "" && bs.LastPlaceID != "" {
			res.OldPlaceID = bs.LastPlaceID
		}
		if bs.LastReason != "" {
			res.OldReason = bs.LastReason
		} else if bs.LastErrorLabel != "" {
			res.OldReason = bs.LastErrorLabel
		}
		delete(v.banStrikes, id)
	}
	delete(v.lastTargets, id)
	delete(v.disconnectedAt, id)
	delete(v.stuckSince, id)
	delete(v.rateZeroSince, id)
	delete(v.rejoinHistory, id)

	if strings.TrimSpace(reason) == "" {
		if res.OldReason != "" {
			reason = res.OldReason
		} else if old.BaseStatus == "dead" {
			reason = "DEAD COOKIE (401)"
		} else {
			reason = "Diganti dari Stok"
		}
	}
	res.OldReason = reason

	// Archive the old account into encrypted Quarantine so it is NEVER permanently lost.
	oldCookie := old.CookiePlain
	if oldCookie == "" && old.CookieEnc != "" {
		if plain, err := winapi.DPAPIDecrypt(old.CookieEnc); err == nil {
			oldCookie = string(plain)
		}
	}
	if oldCookie != "" && oldCookie != cookie {
		v.quarantine = append(v.quarantine, QuarantineRecord{
			ID:            newID(),
			OriginalID:    old.ID,
			Username:      old.Username,
			DisplayName:   old.DisplayName,
			UserID:        old.UserID,
			Group:         old.Group,
			Note:          old.Note,
			CookiePlain:   oldCookie,
			Reason:        reason,
			GameName:      old.LastKnownGameName,
			PlaceID:       res.OldPlaceID,
			QuarantinedAt: time.Now().Format(time.RFC3339),
		})
		if len(v.quarantine) > 500 {
			v.quarantine = v.quarantine[len(v.quarantine)-500:]
		}
		res.Quarantined = true
	}

	// Replace slot with fresh cookie and clear stale identity fields so old ban logs never bleed over.
	v.records[idx].CookiePlain = cookie
	v.records[idx].CookieEnc = ""
	v.records[idx].CookieHash = hashCookie(cookie)
	v.records[idx].BaseStatus = "unchecked"
	v.records[idx].LastError = ""
	v.records[idx].UserID = 0
	v.records[idx].DisplayName = ""
	if hintUser != "" {
		v.records[idx].Username = hintUser
	} else {
		short := id
		if len(short) > 6 {
			short = short[:6]
		}
		v.records[idx].Username = "Akun-" + short
	}

	if err := v.saveLocked(); err != nil {
		v.mu.Unlock()
		return res, err
	}
	v.mu.Unlock()

	// Close old process window if still open
	if res.OldPID != 0 && v.engine != nil {
		v.MarkManuallyClosed(res.OldPID)
		_ = v.engine.ClosePID(res.OldPID)
	}
	if v.tele != nil {
		v.tele.ClearAccountLogCache(res.OldUsername, res.OldUserID, res.OldPID)
	}

	if verify {
		_, _ = v.CheckAccount(id)
	}
	if v.engine != nil {
		v.engine.Log("info", "Cookie slot %s (%s) berhasil diganti & akun lama diarsipkan ke Karantina lokal (%s).", id, res.OldUsername, reason)
	}
	return res, nil
}

// CheckRawCookie verifies a standalone .ROBLOSECURITY cookie against Roblox users/authenticated
// without storing it in the local vault (used by Cloud Hub's verify_stock_batch command).
func (v *Vault) CheckRawCookie(rawCookie string) (valid bool, username string, userID int64, errMsg string) {
	cookie, _ := NormalizeCookie(rawCookie)
	if len(cookie) < 40 {
		return false, "", 0, "Format cookie tidak valid"
	}
	req, err := http.NewRequest("GET", v.authCheckURL, nil)
	if err != nil {
		return false, "", 0, err.Error()
	}
	req.Header.Set("Cookie", ".ROBLOSECURITY="+cookie)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	resp, err := v.http.Do(req)
	if err != nil {
		return false, "", 0, "Gagal terhubung ke Roblox"
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusOK:
		var u robloxAuthUser
		if err := json.Unmarshal(body, &u); err != nil || u.Name == "" {
			return false, "", 0, "Respons Roblox tidak valid"
		}
		return true, u.Name, u.ID, ""
	case http.StatusUnauthorized:
		return false, "", 0, "Cookie mati / expired (HTTP 401)"
	case http.StatusTooManyRequests:
		return false, "", 0, "Rate limit Roblox (HTTP 429)"
	default:
		return false, "", 0, fmt.Sprintf("HTTP %d dari Roblox", resp.StatusCode)
	}
}

// CheckUserPlatformBanned verifies whether a 3/3 confirmed-banned account is banned across the
// Roblox platform ("roblox") or only banned in a specific experience ("game").
// Returns "" if Roblox API checks failed transiently (HTTP 429 / 5xx / timeout) so caller can retry.
func (v *Vault) CheckUserPlatformBanned(userID int64, cookie string) string {
	confirmedNotPlatformBanned := false
	if userID > 0 {
		usersURL := fmt.Sprintf("https://users.roblox.com/v1/users/%d", userID)
		if strings.HasPrefix(v.authCheckURL, "http://127.0.0.1") || strings.HasPrefix(v.authCheckURL, "http://localhost") {
			// Allow unit tests using local httptest server to exercise CheckRawCookie without real network calls
			usersURL = ""
		}
		if usersURL != "" {
			req, err := http.NewRequest(http.MethodGet, usersURL, nil)
			if err == nil {
				req.Header.Set("User-Agent", robloxUserAgent)
				req.Header.Set("Accept", "application/json")
				if resp, rerr := v.http.Do(req); rerr == nil {
					var u struct {
						IsBanned bool `json:"isBanned"`
					}
					decErr := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&u)
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK && decErr == nil {
						if u.IsBanned {
							return "roblox"
						}
						confirmedNotPlatformBanned = true
					}
				}
			}
		}
	}
	if ck := strings.TrimSpace(cookie); ck != "" {
		valid, _, _, errMsg := v.CheckRawCookie(ck)
		if valid {
			confirmedNotPlatformBanned = true
		} else if strings.Contains(errMsg, "401") {
			return "roblox"
		}
	}
	if confirmedNotPlatformBanned {
		return "game"
	}
	return ""
}

// ExportAllForCloudSync collects active and local-quarantined accounts with their cookies strictly
// in RAM so cluster.go can immediately AES-256-GCM encrypt them for opt-in VPS -> Cloud Vault sync.
func (v *Vault) ExportAllForCloudSync() []CloudSyncAccount {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cryptoSess == nil {
		return nil
	}
	out := make([]CloudSyncAccount, 0, len(v.records)+len(v.quarantine))
	for _, r := range v.records {
		ck := strings.TrimSpace(r.CookiePlain)
		if ck == "" {
			continue
		}
		out = append(out, CloudSyncAccount{
			Username: r.Username,
			UserID:   r.UserID,
			Cookie:   ck,
			GameName: r.LastKnownGameName,
			PlaceID:  r.LastKnownPlaceID,
			Source:   "active",
		})
	}
	for _, q := range v.quarantine {
		ck := strings.TrimSpace(q.CookiePlain)
		if ck == "" {
			continue
		}
		out = append(out, CloudSyncAccount{
			Username: q.Username,
			UserID:   q.UserID,
			Cookie:   ck,
			GameName: q.GameName,
			PlaceID:  q.PlaceID,
			Source:   "quarantine",
			Reason:   q.Reason,
		})
	}
	return out
}

// ResetBanStrike clears the suspect/confirmed ban strike state for an account (e.g. on manual retest launch).
func (v *Vault) ResetBanStrike(id string) {
	v.mu.Lock()
	delete(v.banStrikes, id)
	var uname string
	var uid int64
	var pid uint32
	for _, r := range v.records {
		if r.ID == id {
			uname = r.Username
			uid = r.UserID
			break
		}
	}
	if b, ok := v.bindings[id]; ok {
		pid = b.PID
	}
	v.mu.Unlock()
	if v.tele != nil {
		v.tele.ClearAccountLogCache(uname, uid, pid)
	}
}

func (v *Vault) ExportCookies(ids []string, onlyValid bool) (string, int) {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	v.mu.Lock()
	recs := append([]AccountRecord(nil), v.records...)
	v.mu.Unlock()

	var out []string
	for _, r := range recs {
		if len(want) > 0 && !want[r.ID] {
			continue
		}
		if onlyValid && r.BaseStatus == "dead" {
			continue
		}
		tok := r.CookiePlain
		if tok == "" && r.CookieEnc != "" {
			if plain, err := winapi.DPAPIDecrypt(r.CookieEnc); err == nil {
				tok = string(plain)
			}
		}
		if tok == "" {
			continue
		}
		out = append(out, tok)
	}
	return strings.Join(out, "\n"), len(out)
}

func (v *Vault) getDecryptedCookie(id string) (AccountRecord, string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cryptoSess == nil {
		return AccountRecord{}, "", fmt.Errorf("brankas terkunci")
	}
	for _, r := range v.records {
		if r.ID == id {
			if r.CookiePlain != "" {
				return r, r.CookiePlain, nil
			}
			if r.CookieEnc != "" {
				plain, err := winapi.DPAPIDecrypt(r.CookieEnc)
				if err != nil {
					return r, "", fmt.Errorf("gagal dekripsi cookie DPAPI: %v", err)
				}
				return r, string(plain), nil
			}
			return r, "", fmt.Errorf("cookie kosong")
		}
	}
	return AccountRecord{}, "", fmt.Errorf("akun tidak ditemukan")
}

type robloxAuthUser struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

func (v *Vault) CheckAccount(id string) (AccountRecord, error) {
	rec, cookie, err := v.getDecryptedCookie(id)
	if err != nil {
		return rec, err
	}
	var resp *http.Response
	var body []byte
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequest(http.MethodGet, v.authCheckURL, nil)
		if err != nil {
			return rec, err
		}
		req.Header.Set("Cookie", ".ROBLOSECURITY="+cookie)
		req.Header.Set("User-Agent", robloxUserAgent)
		req.Header.Set("Accept", "application/json")

		resp, err = v.http.Do(req)
		if err != nil {
			if attempt < 2 {
				time.Sleep(time.Duration(250*(attempt+1)) * time.Millisecond)
				continue
			}
			nowStr := time.Now().Format("15:04:05")
			v.updateCheckResult(id, rec.Username, rec.DisplayName, rec.UserID, "warning", nowStr, "Jaringan error: "+err.Error())
			return rec, err
		}
		body, _ = io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < 2 {
			delay := time.Duration(400*(1<<attempt)) * time.Millisecond
			time.Sleep(delay)
			continue
		}
		break
	}
	nowStr := time.Now().Format("15:04:05")

	switch resp.StatusCode {
	case http.StatusOK:
		var u robloxAuthUser
		if err := json.Unmarshal(body, &u); err != nil || u.Name == "" {
			v.updateCheckResult(id, rec.Username, rec.DisplayName, rec.UserID, "warning", nowStr, "Respons Roblox tidak valid")
			return rec, fmt.Errorf("respons tidak valid")
		}
		v.updateCheckResult(id, u.Name, u.DisplayName, u.ID, "active", nowStr, "")
		rec.Username = u.Name
		rec.DisplayName = u.DisplayName
		rec.UserID = u.ID
		rec.BaseStatus = "active"
		return rec, nil
	case http.StatusUnauthorized:
		wasDead := rec.BaseStatus == "dead"
		v.updateCheckResult(id, rec.Username, rec.DisplayName, rec.UserID, "dead", nowStr, "Cookie mati / expired (HTTP 401)")
		if !wasDead && v.notifier != nil && v.store.Get().NotifyOnDeadCookie {
			v.notifier.SendEvent("dead_"+rec.ID, "DEAD COOKIE Terdeteksi", fmt.Sprintf("Akun **%s** (Grup: %s) mengembalikan HTTP 401 — cookie expired/mati.", rec.Username, rec.Group), 0xf87171)
		}
		return rec, nil
	case http.StatusForbidden:
		v.updateCheckResult(id, rec.Username, rec.DisplayName, rec.UserID, "warning", nowStr, "Akses ditolak sementara / WAF (HTTP 403) — coba Cek ulang")
		return rec, nil
	case http.StatusTooManyRequests:
		v.updateCheckResult(id, rec.Username, rec.DisplayName, rec.UserID, "warning", nowStr, "Rate limit Roblox (HTTP 429) — coba lagi sebentar")
		return rec, nil
	default:
		v.updateCheckResult(id, rec.Username, rec.DisplayName, rec.UserID, "warning", nowStr, fmt.Sprintf("HTTP %d dari Roblox", resp.StatusCode))
		return rec, nil
	}
}

func (v *Vault) updateCheckResult(id, username, displayName string, userID int64, status, checkedAt, lastErr string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := range v.records {
		if v.records[i].ID == id {
			if username != "" {
				v.records[i].Username = username
			}
			if displayName != "" {
				v.records[i].DisplayName = displayName
			}
			if userID > 0 {
				v.records[i].UserID = userID
			}
			v.records[i].BaseStatus = status
			v.records[i].LastChecked = checkedAt
			v.records[i].LastError = lastErr
			break
		}
	}
	// Deduplicate if two entries resolved to the same Roblox UserID
	if userID > 0 {
		seen := false
		kept := make([]AccountRecord, 0, len(v.records))
		for _, r := range v.records {
			if r.UserID == userID {
				if r.ID == id {
					kept = append(kept, r)
					seen = true
				} else if !seen {
					// keep only the newly checked one
					continue
				} else {
					continue
				}
			} else {
				kept = append(kept, r)
			}
		}
		v.records = kept
	}
	_ = v.saveLocked()
}

func (v *Vault) CheckIDs(ids []string) {
	v.checkMu.Lock()
	if v.checkSt.Running {
		v.checkMu.Unlock()
		return
	}
	v.checkSt = CheckStatus{
		Running: true,
		Total:   len(ids),
		Phase:   fmt.Sprintf("Memeriksa %d cookie...", len(ids)),
	}
	v.checkMu.Unlock()

	go func() {
		defer func() {
			v.checkMu.Lock()
			v.checkSt.Running = false
			v.checkSt.Phase = fmt.Sprintf("Selesai (%d valid, %d mati)", v.checkSt.Valid, v.checkSt.Dead)
			v.checkMu.Unlock()
		}()

		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, id := range ids {
			wg.Add(1)
			sem <- struct{}{}
			go func(accID string) {
				defer wg.Done()
				defer func() { <-sem }()
				rec, _ := v.CheckAccount(accID)
				v.checkMu.Lock()
				v.checkSt.Done++
				if rec.BaseStatus == "active" {
					v.checkSt.Valid++
				} else if rec.BaseStatus == "dead" {
					v.checkSt.Dead++
				}
				v.checkSt.Phase = fmt.Sprintf("Cek cookie %d/%d...", v.checkSt.Done, v.checkSt.Total)
				v.checkMu.Unlock()
			}(id)
		}
		wg.Wait()
		v.engine.Log("info", "Pengecekan cookie selesai: %d akun dicek.", len(ids))
	}()
}

func (v *Vault) CheckAll() int {
	v.mu.Lock()
	ids := make([]string, 0, len(v.records))
	for _, r := range v.records {
		ids = append(ids, r.ID)
	}
	v.mu.Unlock()
	if len(ids) > 0 {
		v.CheckIDs(ids)
	}
	return len(ids)
}

func (v *Vault) GetCheckStatus() CheckStatus {
	v.checkMu.Lock()
	defer v.checkMu.Unlock()
	return v.checkSt
}

func (v *Vault) SetTelemetry(t *telemetry.Manager) {
	v.mu.Lock()
	v.tele = t
	v.mu.Unlock()
}

func (v *Vault) AllUserIDs() []int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	var ids []int64
	for _, r := range v.records {
		if r.UserID > 0 {
			ids = append(ids, r.UserID)
		}
	}
	return ids
}

// AnyValidCookie returns one valid .ROBLOSECURITY cookie from the unlocked vault
// so the Roblox Presence API returns accurate real-time online/in-game/offline status.
func (v *Vault) AnyValidCookie() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cryptoSess == nil {
		return ""
	}
	for _, r := range v.records {
		if r.BaseStatus == "active" && r.CookiePlain != "" {
			return r.CookiePlain
		}
	}
	for _, r := range v.records {
		if r.BaseStatus != "dead" && r.CookiePlain != "" {
			return r.CookiePlain
		}
	}
	return ""
}

// CookieForUserID returns the decrypted .ROBLOSECURITY cookie for a specific UserID (unlocked vault only)
// so Roblox Presence API can return exact game titles for self-queries on non-friend / Volt accounts.
func (v *Vault) CookieForUserID(userID int64) string {
	if userID <= 0 {
		return ""
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cryptoSess == nil {
		return ""
	}
	for _, r := range v.records {
		if r.UserID == userID && r.BaseStatus != "dead" && r.CookiePlain != "" {
			return r.CookiePlain
		}
	}
	return ""
}

// matchWindowTitleExact prevents false-matches like "farm1" matching "farm10 [PID 1234]".
func matchWindowTitleExact(title, username string) bool {
	return matchWindowTitleWithPrefixes(title, username, "")
}

func matchWindowTitleWithPrefixes(title, username, extraPrefixes string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	u := strings.ToLower(strings.TrimSpace(username))
	if t == "" || u == "" {
		return false
	}
	if t == u || strings.HasPrefix(t, u+" [pid ") || strings.HasPrefix(t, u+" - ") {
		return true
	}
	for _, p := range strings.Split(extraPrefixes, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		if strings.HasPrefix(t, p+" "+u) || strings.HasPrefix(t, p+" - "+u) || strings.HasPrefix(t, p+": "+u) {
			return true
		}
	}
	return false
}

// ListWithLiveState merges stored vault records with live Roblox process & game telemetry.
func (v *Vault) ListWithLiveState() ([]AccountView, SummaryCounts) {
	clients := v.engine.ListClients()
	clientByPID := make(map[uint32]optimizer.ClientInstance, len(clients))
	for _, c := range clients {
		clientByPID[c.PID] = c
	}
	cfg := v.store.Get()

	v.mu.Lock()
	defer v.mu.Unlock()

	if v.cryptoSess == nil {
		return []AccountView{}, SummaryCounts{}
	}

	// Track which PIDs are already bound to live accounts
	usedPIDs := make(map[uint32]bool)
	bindingsDirty := false
	for accID, b := range v.bindings {
		if _, alive := clientByPID[b.PID]; alive {
			usedPIDs[b.PID] = true
		} else {
			delete(v.bindings, accID)
			bindingsDirty = true
		}
	}

	// Auto-reattach unbound running RobloxPlayerBeta.exe windows (zero relaunch needed after restart/update!)
	// 1) Exact-prefix match on Window Title (e.g. "hardlinegame14837 [PID 25020]") — prevents farm1 vs farm10 collision!
	for _, r := range v.records {
		if _, already := v.bindings[r.ID]; already || r.Username == "" {
			continue
		}
		for _, c := range clients {
			if usedPIDs[c.PID] {
				continue
			}
			if matchWindowTitleWithPrefixes(c.Title, r.Username, cfg.RobloxWindowPrefixes) {
				src := "Volt"
				if strings.Contains(c.Title, " [PID ") {
					src = "HLM"
				}
				rb := &runtimeBinding{PID: c.PID, LaunchedAt: time.Now().Add(-30 * time.Second), Source: src}
				if tgt, ok := v.lastTargets[r.ID]; ok {
					rb.PlaceID = tgt.PlaceID
					rb.JobID = tgt.JobID
					rb.PrivateCode = tgt.PrivateCode
				}
				v.bindings[r.ID] = rb
				usedPIDs[c.PID] = true
				bindingsDirty = true
				break
			}
		}
	}

	// 2) Match remaining unbound accounts via active Roblox log UserID/Username (typically launched via Volt / external)
	if v.tele != nil {
		for _, r := range v.records {
			if _, already := v.bindings[r.ID]; already {
				continue
			}
			if pid := v.tele.FindRunningPIDForUser(r.Username, r.UserID, clientByPID, usedPIDs); pid != 0 {
				v.bindings[r.ID] = &runtimeBinding{PID: pid, LaunchedAt: time.Now().Add(-30 * time.Second), Source: "Volt"}
				usedPIDs[pid] = true
				bindingsDirty = true
			}
		}
	}

	if bindingsDirty {
		v.saveBindingsLocked()
	}

	views := make([]AccountView, 0, len(v.records))
	counts := SummaryCounts{Total: len(v.records)}

	for idxRec, r := range v.records {
		av := AccountView{
			ID:          r.ID,
			Username:    r.Username,
			DisplayName: r.DisplayName,
			UserID:      r.UserID,
			Group:       r.Group,
			Note:        r.Note,
			LastChecked: r.LastChecked,
			LastError:   r.LastError,
		}

		// Check if bound PID is still alive
		var live *optimizer.ClientInstance
		if b, ok := v.bindings[r.ID]; ok {
			if c, alive := clientByPID[b.PID]; alive {
				cp := c
				live = &cp
				av.PID = c.PID
				av.WorkingMB = c.WorkingMB
				av.PrivateMB = c.PrivateMB
				av.Width = c.Width
				av.Height = c.Height
				av.CpuCapped = c.CpuCapped
				av.CpuCapPct = c.CpuCapPct
				av.EcoQoS = c.EcoQoS
				av.Minimized = c.Minimized
				av.Hung = c.Hung
				av.UptimeSec = int64(time.Since(b.LaunchedAt).Seconds())
				if b.Source == "Volt" {
					av.LaunchSource = "Volt"
				} else {
					av.LaunchSource = "HLM"
				}
			}
		}

		if v.tele != nil {
			av.Telemetry = v.tele.Get(r.Username, r.UserID, av.PID)
			if b, ok := v.bindings[r.ID]; ok && b.PlaceID != "" {
				if av.Telemetry == nil {
					av.Telemetry = &telemetry.AccountTelemetry{Username: r.Username, UserID: r.UserID, PlaceID: b.PlaceID}
				} else if av.Telemetry.PlaceID == "" {
					av.Telemetry.PlaceID = b.PlaceID
				}
				if av.Telemetry.GameName == "" {
					if gName := v.tele.EnsurePlaceName(b.PlaceID); gName != "" {
						av.Telemetry.GameName = gName
					}
				}
			}
		}

		// v6.1: Persist LastKnownGameName/PlaceID per account (flushed every 5m so it survives VPS reboots)
		if av.Telemetry != nil {
			if av.Telemetry.GameName != "" && av.Telemetry.GameName != r.LastKnownGameName {
				v.records[idxRec].LastKnownGameName = av.Telemetry.GameName
				v.gameMetaDirty = true
			}
			if av.Telemetry.PlaceID != "" && av.Telemetry.PlaceID != r.LastKnownPlaceID {
				v.records[idxRec].LastKnownPlaceID = av.Telemetry.PlaceID
				v.gameMetaDirty = true
			}
			if av.Telemetry.GameName == "" && r.LastKnownGameName != "" {
				av.Telemetry.GameName = r.LastKnownGameName
			}
			if av.Telemetry.PlaceID == "" && r.LastKnownPlaceID != "" {
				av.Telemetry.PlaceID = r.LastKnownPlaceID
			}
		} else if r.LastKnownGameName != "" || r.LastKnownPlaceID != "" {
			av.Telemetry = &telemetry.AccountTelemetry{
				Username: r.Username,
				UserID:   r.UserID,
				GameName: r.LastKnownGameName,
				PlaceID:  r.LastKnownPlaceID,
			}
		}

		// Anti-False-Ban 3-Strike State Machine (1/3 -> 2/3 -> Confirmed 3/3)
		nowEval := time.Now()
		rawBanDetected := av.Telemetry != nil && av.Telemetry.LogErrorKind == "banned"
		if rawBanDetected {
			sig := av.Telemetry.LogErrorSig
			if sig == "" {
				sig = "mem|" + av.Telemetry.LogErrorCode
			}
			bs := v.banStrikes[r.ID]
			if bs == nil {
				placeID := ""
				if av.Telemetry.PlaceID != "" {
					placeID = av.Telemetry.PlaceID
				} else if b, ok := v.bindings[r.ID]; ok && b.PlaceID != "" {
					placeID = b.PlaceID
				} else if lt, ok := v.lastTargets[r.ID]; ok && lt.PlaceID != "" {
					placeID = lt.PlaceID
				} else {
					placeID = cfg.DefaultPlaceID
				}
				bs = &banStrikeState{
					Strikes:        1,
					LastLogSig:     sig,
					LastReason:     av.Telemetry.LogErrorReason,
					LastErrorLabel: av.Telemetry.LogError,
					LastErrorCode:  av.Telemetry.LogErrorCode,
					LastPlaceID:    placeID,
					NextVerifyAt:   nowEval.Add(10 * time.Second),
					UpdatedAt:      nowEval,
				}
				v.banStrikes[r.ID] = bs
			} else if sig != bs.LastLogSig {
				if bs.Strikes < 3 {
					bs.Strikes++
				}
				bs.LastLogSig = sig
				if av.Telemetry.LogErrorReason != "" {
					bs.LastReason = av.Telemetry.LogErrorReason
				}
				if av.Telemetry.LogError != "" {
					bs.LastErrorLabel = av.Telemetry.LogError
				}
				if av.Telemetry.LogErrorCode != "" {
					bs.LastErrorCode = av.Telemetry.LogErrorCode
				}
				if av.Telemetry.PlaceID != "" {
					bs.LastPlaceID = av.Telemetry.PlaceID
				}
				bs.UpdatedAt = nowEval
				if bs.Strikes == 2 {
					bs.NextVerifyAt = nowEval.Add(18 * time.Second)
				} else if bs.Strikes >= 3 {
					bs.NextVerifyAt = time.Time{}
				}
			}
		} else if bs := v.banStrikes[r.ID]; bs != nil {
			// Account recovered and is genuinely alive in-game -> clear suspect/ban strikes!
			recovered := (live != nil && av.UptimeSec >= 45 && (av.Telemetry == nil || av.Telemetry.LogError == "")) ||
				(av.Telemetry != nil && (av.Telemetry.PresenceType == 2 || av.Telemetry.LiveHealthy))
			if recovered {
				delete(v.banStrikes, r.ID)
			}
		}

		activeStrike := v.banStrikes[r.ID]
		if activeStrike != nil {
			av.BanStrikes = activeStrike.Strikes
			av.BanConfirmed = activeStrike.Strikes >= 3
			av.BanScope = activeStrike.BanScope
			// v6.1.1: Verify true Game-Ban vs Banned Roblox on strike 3/3 with retry on transient 429/timeout
			canCheckScope := !activeStrike.ScopeChecked && (activeStrike.ScopeNextRetry.IsZero() || !nowEval.Before(activeStrike.ScopeNextRetry))
			if activeStrike.Strikes >= 3 && canCheckScope {
				activeStrike.ScopeChecked = true
				recID := r.ID
				recUID := r.UserID
				recCk := r.CookiePlain
				go func() {
					scope := v.CheckUserPlatformBanned(recUID, recCk)
					v.mu.Lock()
					if st := v.banStrikes[recID]; st != nil {
						if scope != "" {
							st.BanScope = scope
						} else if st.ScopeRetries < 2 {
							st.ScopeRetries++
							st.ScopeChecked = false
							st.ScopeNextRetry = time.Now().Add(60 * time.Second)
						}
					}
					v.mu.Unlock()
				}()
			}
		}

		// Determine accurate real-time status (OFFLINE means genuinely off, never misleading "ACTIVE")
		switch {
		case activeStrike != nil && activeStrike.Strikes >= 3:
			av.Status = "banned"
			av.StatusLabel = "CONFIRMED BANNED (3/3)"
			if av.LastError == "" && activeStrike.LastErrorLabel != "" {
				av.LastError = activeStrike.LastErrorLabel
			}
			counts.Banned++
		case activeStrike != nil && activeStrike.Strikes > 0 && (rawBanDetected || live == nil):
			av.Status = "suspect_ban"
			av.StatusLabel = fmt.Sprintf("SUSPECT BAN (%d/3)", activeStrike.Strikes)
			if av.LastError == "" && activeStrike.LastErrorLabel != "" {
				av.LastError = activeStrike.LastErrorLabel
			}
			counts.SuspectBan++
			counts.Warning++
		case live != nil && av.UptimeSec < 25:
			av.Status = "running"
			av.StatusLabel = "BOOTING"
			counts.Running++
		case av.Telemetry != nil && av.Telemetry.LogError != "" && (live != nil || av.Telemetry.PresenceType != 2):
			av.Status = "warning"
			av.StatusLabel = strings.ToUpper(av.Telemetry.LogError)
			counts.Warning++
		case live != nil && (live.Hung || (cfg.LeakThresholdMB > 0 && live.PrivateMB > float64(cfg.LeakThresholdMB))):
			av.Status = "warning"
			if live.Hung {
				av.StatusLabel = "NOT RESPONDING"
			} else {
				av.StatusLabel = "HIGH RAM"
			}
			counts.Warning++
		case live != nil && av.Telemetry != nil && av.Telemetry.PresenceUpdatedAt != "" && av.Telemetry.PresenceType != 2 &&
			(av.UptimeSec >= 75 || (av.UptimeSec >= 45 && av.WorkingMB > 0 && av.WorkingMB < 1100)):
			av.Status = "warning"
			av.StatusLabel = "NOT IN-GAME"
			counts.Warning++
		case live != nil && live.Minimized:
			av.Status = "sleep"
			av.StatusLabel = "GHOST AFK"
			counts.Sleep++
		case live != nil:
			av.Status = "running"
			if av.Telemetry != nil && av.Telemetry.HasCurrency {
				av.StatusLabel = "FARMING"
			} else {
				av.StatusLabel = "RUNNING"
			}
			counts.Running++
		case av.Telemetry != nil && av.Telemetry.PresenceType == 2:
			av.Status = "running"
			av.LaunchSource = "Volt"
			if av.Telemetry.HasCurrency {
				av.StatusLabel = "FARMING"
			} else {
				av.StatusLabel = "IN-GAME"
			}
			counts.Running++
		case r.BaseStatus == "dead":
			av.Status = "dead"
			av.StatusLabel = "DEAD COOKIE"
			counts.Dead++
		case r.BaseStatus == "warning":
			av.Status = "warning"
			av.StatusLabel = "WARNING"
			counts.Warning++
		case av.Telemetry != nil && av.Telemetry.PresenceType == 1:
			av.Status = "active"
			av.StatusLabel = "ONLINE WEB"
			counts.Active++
		default:
			av.Status = "active"
			av.StatusLabel = "OFFLINE"
			counts.Active++
		}
		views = append(views, av)
	}

	if v.gameMetaDirty && v.cryptoSess != nil && (v.lastGameMetaSave.IsZero() || time.Since(v.lastGameMetaSave) >= 5*time.Minute) {
		if err := v.saveLocked(); err == nil {
			v.gameMetaDirty = false
			v.lastGameMetaSave = time.Now()
		}
	}

	sort.SliceStable(views, func(i, j int) bool {
		// Running / Sleep first, then Confirmed Banned / Suspect Ban / Warning, then Offline/OnlineWeb, Dead
		order := map[string]int{"running": 0, "sleep": 1, "banned": 2, "suspect_ban": 3, "warning": 4, "active": 5, "dead": 6}
		if order[views[i].Status] != order[views[j].Status] {
			return order[views[i].Status] < order[views[j].Status]
		}
		return strings.ToLower(views[i].Username) < strings.ToLower(views[j].Username)
	})
	return views, counts
}

// ClearStaleRobloxCookies removes shared %LOCALAPPDATA%\Roblox\LocalStorage\RobloxCookies.dat
// (and its backup/journal files) before launching a new account so Login/Negotiate.ashx never collides
// with a previous account's cached cookie (the #1 cause of "Authentication Failed — Error Code: 403").
// Running Roblox clients keep their authenticated session in memory and are unaffected; locked files are skipped safely.
func ClearStaleRobloxCookies(localAppData string) int {
	base := strings.TrimSpace(localAppData)
	if base == "" {
		return 0
	}
	lsDir := filepath.Join(base, "Roblox", "LocalStorage")
	targets := []string{
		"RobloxCookies.dat",
		"RobloxCookies.dat.bak",
		"RobloxCookies.dat-journal",
		"RobloxCookies.dat-wal",
		"RobloxCookies.dat-shm",
	}
	removed := 0
	for _, name := range targets {
		p := filepath.Join(lsDir, name)
		if err := os.Remove(p); err == nil {
			removed++
		}
	}
	return removed
}

func (v *Vault) clearStaleRobloxCookies() int {
	return ClearStaleRobloxCookies(v.robloxLocalAppData)
}

// SweepRobloxErrorDialogs scans and automatically dismisses blocking native Windows Roblox error
// MessageBoxes (such as "Authentication Failed — Error Code: 403" and "Roblox Crash"), terminates
// their zombie PID, clears stale RobloxCookies.dat on 403, and unbinds any affected account so
// Auto-Rejoin can recover it smoothly.
func (v *Vault) SweepRobloxErrorDialogs() []winapi.RobloxErrorDialog {
	findFn := v.findErrorDialogsFn
	dismissFn := v.dismissErrorDialogFn
	if findFn == nil {
		findFn = winapi.FindRobloxErrorDialogs
	}
	if dismissFn == nil {
		dismissFn = winapi.DismissAndTerminateDialog
	}
	dialogs := findFn()
	if len(dialogs) == 0 {
		return nil
	}
	cleared403 := false
	for _, d := range dialogs {
		_ = dismissFn(d)
		if d.Code == "403" && !cleared403 {
			v.clearStaleRobloxCookies()
			cleared403 = true
		}
		var boundAccID, boundName string
		v.mu.Lock()
		for accID, b := range v.bindings {
			if b != nil && b.PID != 0 && b.PID == d.PID {
				boundAccID = accID
				delete(v.bindings, accID)
				if _, hasTarget := v.lastTargets[accID]; hasTarget {
					// Backdate disconnectedAt so Auto-Rejoin recovers within ~5s instead of waiting 20s
					v.disconnectedAt[accID] = time.Now().Add(-15 * time.Second)
				}
				for _, r := range v.records {
					if r.ID == accID {
						boundName = r.Username
						break
					}
				}
				break
			}
		}
		if boundAccID != "" {
			v.saveBindingsLocked()
		}
		v.mu.Unlock()

		if boundName != "" {
			v.engine.Log("warn", "[Anti-403] Popup %q (Code %s) terdeteksi pada %s (PID %d) -> ditutup otomatis & RobloxCookies.dat dibersihkan.", d.Title, d.Code, boundName, d.PID)
		} else {
			v.engine.Log("warn", "[Anti-403] Popup %q (%s, PID %d, Code %s) ditutup otomatis.", d.Title, d.ExeName, d.PID, d.Code)
		}
	}
	return dialogs
}

// GetAuthTicket exchanges a .ROBLOSECURITY cookie for a one-time rbx-authentication-ticket,
// automatically retrying transient CSRF/403/429/5xx responses with short backoff.
func (v *Vault) GetAuthTicket(cookie string) (string, error) {
	doPost := func(csrf string) (*http.Response, error) {
		req, err := http.NewRequest(http.MethodPost, v.authTicketURL, strings.NewReader("{}"))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Cookie", ".ROBLOSECURITY="+cookie)
		req.Header.Set("Referer", "https://www.roblox.com/")
		req.Header.Set("Origin", "https://www.roblox.com")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", robloxUserAgent)
		if csrf != "" {
			req.Header.Set("x-csrf-token", csrf)
		}
		return v.http.Do(req)
	}

	maxAttempts := 1 + len(v.authRetryBackoffs)
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var lastErr error

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 && attempt-1 < len(v.authRetryBackoffs) {
			time.Sleep(v.authRetryBackoffs[attempt-1])
		}

		resp, err := doPost("")
		if err != nil {
			lastErr = err
			continue
		}
		csrf := resp.Header.Get("x-csrf-token")
		status1 := resp.StatusCode
		_ = resp.Body.Close()

		if status1 == http.StatusUnauthorized {
			return "", fmt.Errorf("cookie kadaluarsa / tidak valid (HTTP 401)")
		}
		if csrf != "" {
			resp, err = doPost(csrf)
			if err != nil {
				lastErr = err
				continue
			}
			status2 := resp.StatusCode
			ticket := resp.Header.Get("rbx-authentication-ticket")
			_ = resp.Body.Close()

			if status2 == http.StatusUnauthorized {
				return "", fmt.Errorf("cookie kadaluarsa / tidak valid (HTTP 401)")
			}
			if ticket != "" {
				return ticket, nil
			}
			lastErr = fmt.Errorf("rbx-authentication-ticket kosong (HTTP %d)", status2)
			if status2 == http.StatusForbidden || status2 == http.StatusTooManyRequests || status2 >= 500 {
				continue
			}
			return "", lastErr
		}

		if status1 == http.StatusOK {
			lastErr = fmt.Errorf("rbx-authentication-ticket kosong (HTTP 200)")
			continue
		}
		lastErr = fmt.Errorf("gagal memperoleh CSRF token Roblox (HTTP %d)", status1)
		if status1 == http.StatusForbidden || status1 == http.StatusTooManyRequests || status1 >= 500 {
			continue
		}
		return "", lastErr
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("gagal memperoleh auth ticket Roblox")
	}
	return "", lastErr
}

func randomTrackerID() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000000000))
	if err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano()%900000000000+100000000000)
	}
	return fmt.Sprintf("%d", n.Int64()+100000000000)
}

var reLinkCode = regexp.MustCompile(`(?:privateServerLinkCode|linkCode)=([A-Za-z0-9_-]+)`)
var rePlaceID = regexp.MustCompile(`/games/(\d+)`)

// RobloxLaunchParams contains both the protocol URI and decomposed arguments
// for direct RobloxPlayerBeta.exe fallback launching when Windows URI handlers are missing.
type RobloxLaunchParams struct {
	URI              string
	LauncherURL      string
	BrowserTrackerID string
	LaunchTimeMs     int64
}

// BuildRobloxLaunchParams constructs the official roblox-player: launch URI and direct-launch arguments.
func BuildRobloxLaunchParams(ticket, placeInput, jobID, privateCode string) (RobloxLaunchParams, error) {
	placeID := strings.TrimSpace(placeInput)
	if m := rePlaceID.FindStringSubmatch(placeID); len(m) >= 2 {
		placeID = m[1]
	}
	if privateCode == "" {
		if m := reLinkCode.FindStringSubmatch(placeInput); len(m) >= 2 {
			privateCode = m[1]
		}
	}
	if placeID == "" {
		return RobloxLaunchParams{}, fmt.Errorf("Place ID wajib diisi")
	}

	btid := randomTrackerID()
	launchTime := time.Now().UnixMilli()

	var launcherURL string
	switch {
	case strings.TrimSpace(privateCode) != "":
		code := strings.TrimSpace(privateCode)
		if m := reLinkCode.FindStringSubmatch(code); len(m) >= 2 {
			code = m[1]
		}
		launcherURL = fmt.Sprintf(
			"https://assetgame.roblox.com/game/PlaceLauncher.ashx?request=RequestPrivateGame&browserTrackerId=%s&placeId=%s&linkCode=%s",
			btid, url.QueryEscape(placeID), url.QueryEscape(code),
		)
	case strings.TrimSpace(jobID) != "":
		launcherURL = fmt.Sprintf(
			"https://assetgame.roblox.com/game/PlaceLauncher.ashx?request=RequestGameJob&browserTrackerId=%s&placeId=%s&gameId=%s&isPlayTogetherGame=false",
			btid, url.QueryEscape(placeID), url.QueryEscape(strings.TrimSpace(jobID)),
		)
	default:
		launcherURL = fmt.Sprintf(
			"https://assetgame.roblox.com/game/PlaceLauncher.ashx?request=RequestGame&browserTrackerId=%s&placeId=%s&isPlayTogetherGame=false",
			btid, url.QueryEscape(placeID),
		)
	}

	uri := fmt.Sprintf(
		"roblox-player:1+launchmode:play+gameinfo:%s+launchtime:%d+placelauncherurl:%s+browsertrackerid:%s+robloxLocale:en_us+gameLocale:en_us+channel:+LaunchExp:InApp",
		ticket, launchTime, url.QueryEscape(launcherURL), btid,
	)
	return RobloxLaunchParams{
		URI:              uri,
		LauncherURL:      launcherURL,
		BrowserTrackerID: btid,
		LaunchTimeMs:     launchTime,
	}, nil
}

// BuildRobloxPlayerURI constructs the official roblox-player: protocol launch URI.
func BuildRobloxPlayerURI(ticket, placeInput, jobID, privateCode string) (string, error) {
	p, err := BuildRobloxLaunchParams(ticket, placeInput, jobID, privateCode)
	if err != nil {
		return "", err
	}
	return p.URI, nil
}

// BuildDirectRobloxArgs formats command-line arguments for direct execution of RobloxPlayerBeta.exe
// or a bootstrapper (Bloxstrap.exe / Fishstrap.exe / RobloxPlayerLauncher.exe).
func BuildDirectRobloxArgs(exeKind, ticket string, params RobloxLaunchParams) []string {
	if exeKind == "launcher" {
		return []string{params.URI}
	}
	return []string{
		"--play",
		"-a", "https://www.roblox.com/Login/Negotiate.ashx",
		"-t", ticket,
		"-j", params.LauncherURL,
		"-b", params.BrowserTrackerID,
		"--launchtime=" + strconv.FormatInt(params.LaunchTimeMs, 10),
		"--rloc", "en_us",
		"--gloc", "en_us",
	}
}

type DirectWaveRequest struct {
	AccountIDs  []string `json:"accountIds"`
	PlaceID     string   `json:"placeId"`
	JobID       string   `json:"jobId"`
	PrivateCode string   `json:"privateCode"`
}

func (v *Vault) GetWaveStatus() DirectWaveStatus {
	v.waveMu.Lock()
	defer v.waveMu.Unlock()
	cp := v.wave
	cp.LaunchedIDs = append([]string(nil), v.wave.LaunchedIDs...)
	return cp
}

func (v *Vault) CancelWave() {
	v.waveMu.Lock()
	cancel := v.waveCancel
	v.waveMu.Unlock()
	if cancel != nil {
		cancel()
		v.engine.Log("warn", "Direct Cookie Wave-Launch dibatalkan.")
	}
}

func (v *Vault) StartDirectWave(req DirectWaveRequest) error {
	cfg := v.store.Get()
	if cfg.ExecutorCompanionMode {
		msg := "Mode Executor Companion (Volt-Safe) aktif — nonaktifkan dulu di Settings jika ingin meluncurkan Roblox langsung dari HLMANAGER"
		v.engine.Log("warn", "%s", msg)
		return fmt.Errorf("%s", msg)
	}
	if len(req.AccountIDs) == 0 {
		return fmt.Errorf("pilih minimal 1 akun untuk diluncurkan")
	}
	if strings.TrimSpace(req.PlaceID) == "" {
		return fmt.Errorf("Place ID game wajib diisi")
	}

	// Auto-skip Banned (600) accounts during multi-account mass launches
	if len(req.AccountIDs) > 1 && v.IsUnlocked() {
		views, _ := v.ListWithLiveState()
		if len(views) > 0 {
			bannedMap := make(map[string]string)
			for _, av := range views {
				if av.Status == "banned" {
					bannedMap[av.ID] = av.Username
				}
			}
			if len(bannedMap) > 0 {
				filtered := make([]string, 0, len(req.AccountIDs))
				skipped := 0
				for _, id := range req.AccountIDs {
					if _, isBan := bannedMap[id]; isBan {
						skipped++
						continue
					}
					filtered = append(filtered, id)
				}
				if skipped > 0 {
					v.engine.Log("warn", "Auto-Skip Banned: melewati %d akun berstatus CONFIRMED BANNED (3/3) dari antrean Launch massal.", skipped)
					if len(filtered) == 0 {
						return fmt.Errorf("semua akun yang dipilih berstatus CONFIRMED BANNED (3/3)")
					}
					req.AccountIDs = filtered
				}
			}
		}
	} else if len(req.AccountIDs) == 1 && v.IsUnlocked() {
		id := req.AccountIDs[0]
		v.mu.Lock()
		isConfirmed := v.banStrikes[id] != nil && v.banStrikes[id].Strikes >= 3
		v.mu.Unlock()
		if isConfirmed {
			v.ResetBanStrike(id)
		}
	}

	v.waveMu.Lock()
	if v.wave.Running {
		v.waveMu.Unlock()
		return fmt.Errorf("Wave-Launch sedang berjalan")
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.waveCancel = cancel
	v.wave = DirectWaveStatus{
		Running:     true,
		Total:       len(req.AccountIDs),
		Phase:       "Menyiapkan Multi-Instance Mutex & antrean...",
		LaunchedIDs: []string{},
	}
	v.waveMu.Unlock()

	// Persist last used PlaceID & JobID
	_ = v.store.Update(func(c *config.Config) {
		c.DefaultPlaceID = strings.TrimSpace(req.PlaceID)
		c.DefaultJobID = strings.TrimSpace(req.JobID)
	})

	// Ensure Multi-Instance Mutex is active automatically when launching multiple accounts!
	if !v.holder.Status().Active {
		if st, err := v.holder.EnableWithName(cfg.RobloxMutexName); err != nil {
			v.engine.Log("error", "Gagal mengaktifkan Multi-Instance Mutex: %v", err)
		} else {
			v.engine.Log("info", "Multi-Instance Mutex otomatis aktif (%s, EventOwned=%v, Conflict=%v).", st.EventName, st.EventOwned, st.Conflict)
		}
	}

	go v.runDirectWave(ctx, req)
	return nil
}

// RestartAccounts closes active Roblox PIDs for the specified accounts and relaunches them cleanly.
func (v *Vault) RestartAccounts(accountIDs []string, placeID, jobID, privateCode string) error {
	if len(accountIDs) == 0 {
		return fmt.Errorf("pilih minimal 1 akun untuk di-restart")
	}
	cfg := v.store.Get()
	resolvedPlace := strings.TrimSpace(placeID)
	resolvedJob := strings.TrimSpace(jobID)
	resolvedPriv := strings.TrimSpace(privateCode)

	var pidsToClose []uint32
	v.mu.Lock()
	for _, id := range accountIDs {
		if b, ok := v.bindings[id]; ok && b.PID != 0 {
			pidsToClose = append(pidsToClose, b.PID)
			if resolvedPlace == "" && b.PlaceID != "" {
				resolvedPlace = b.PlaceID
				if resolvedJob == "" {
					resolvedJob = b.JobID
				}
				if resolvedPriv == "" {
					resolvedPriv = b.PrivateCode
				}
			}
			delete(v.bindings, id)
		}
		if resolvedPlace == "" {
			if lt, ok := v.lastTargets[id]; ok && lt.PlaceID != "" {
				resolvedPlace = lt.PlaceID
				if resolvedJob == "" {
					resolvedJob = lt.JobID
				}
				if resolvedPriv == "" {
					resolvedPriv = lt.PrivateCode
				}
			}
		}
	}
	v.saveBindingsLocked()
	v.mu.Unlock()

	for _, pid := range pidsToClose {
		_ = v.engine.ClosePID(pid)
	}
	if len(pidsToClose) > 0 {
		time.Sleep(1500 * time.Millisecond)
	}
	if resolvedPlace == "" {
		resolvedPlace = strings.TrimSpace(cfg.DefaultPlaceID)
	}
	if resolvedPlace == "" {
		return fmt.Errorf("Place ID tidak ditemukan untuk restart akun — isi Place ID terlebih dahulu")
	}
	return v.StartDirectWave(DirectWaveRequest{
		AccountIDs:  accountIDs,
		PlaceID:     resolvedPlace,
		JobID:       resolvedJob,
		PrivateCode: resolvedPriv,
	})
}

func (v *Vault) setWavePhase(phase, errMsg string) {
	v.waveMu.Lock()
	v.wave.Phase = phase
	if errMsg != "" {
		v.wave.LastError = errMsg
	}
	v.waveMu.Unlock()
}

func (v *Vault) runDirectWave(ctx context.Context, req DirectWaveRequest) {
	defer func() {
		v.waveMu.Lock()
		v.wave.Running = false
		v.wave.CurrentAccount = ""
		if v.wave.Phase == "" || strings.HasPrefix(v.wave.Phase, "Menunggu") || strings.HasPrefix(v.wave.Phase, "Meluncurkan") {
			v.wave.Phase = "Selesai"
		}
		v.waveCancel = nil
		v.waveMu.Unlock()
	}()

	v.engine.Log("info", "Direct Cookie Wave-Launch dimulai untuk %d akun (PlaceID: %s).", len(req.AccountIDs), req.PlaceID)

	for idx, accID := range req.AccountIDs {
		if ctx.Err() != nil {
			v.setWavePhase("Dibatalkan", "")
			return
		}
		cfg := v.store.Get()

		// Skip if this account already has a live bound PID
		v.mu.Lock()
		bound := v.bindings[accID]
		v.mu.Unlock()
		if bound != nil {
			alive := false
			for _, c := range v.engine.ListClients() {
				if c.PID == bound.PID {
					alive = true
					break
				}
			}
			if alive {
				v.engine.Log("info", "Akun ID %s sudah aktif (PID %d), dilewati agar tidak Error 273.", accID, bound.PID)
				continue
			}
		}

		// Wait until system CPU & Commit RAM are healthy before next account
		if idx > 0 {
			if err := v.waitSystemCalm(ctx, cfg); err != nil {
				v.setWavePhase("Dihentikan demi keamanan RAM", err.Error())
				v.engine.Log("warn", "Direct Wave-Launch berhenti: %v", err)
				return
			}
		}

		rec, cookie, err := v.getDecryptedCookie(accID)
		if err != nil {
			v.waveMu.Lock()
			v.wave.Failed++
			v.wave.LastError = err.Error()
			v.waveMu.Unlock()
			continue
		}

		maxLaunchAttempts := 1 + len(v.launchRetryBackoffs)
		if maxLaunchAttempts < 1 {
			maxLaunchAttempts = 1
		}

		var finalPID uint32
		var launchSucceeded bool
		var watchElapsed time.Duration

		for attempt := 0; attempt < maxLaunchAttempts; attempt++ {
			if ctx.Err() != nil {
				v.setWavePhase("Dibatalkan", "")
				return
			}
			if attempt > 0 {
				backoff := 4 * time.Second
				if attempt-1 < len(v.launchRetryBackoffs) {
					backoff = v.launchRetryBackoffs[attempt-1]
				}
				v.setWavePhase(fmt.Sprintf("[%d/%d] Anti-403: retry %s (%d/%d) dalam %d dtk...", idx+1, len(req.AccountIDs), rec.Username, attempt+1, maxLaunchAttempts, int(backoff.Seconds())), "")
				v.engine.Log("warn", "[Anti-403] %s terkena Error Code 403 saat autentikasi -> membersihkan RobloxCookies.dat & mencoba ulang (%d/%d) dalam %d dtk...", rec.Username, attempt+1, maxLaunchAttempts, int(backoff.Seconds()))
				select {
				case <-ctx.Done():
					v.setWavePhase("Dibatalkan", "")
					return
				case <-time.After(backoff):
				}
			}

			// Clear any stale shared RobloxCookies.dat before negotiating a fresh account ticket
			v.clearStaleRobloxCookies()
			// Sweep any lingering native Roblox error popups before launching the next client
			v.SweepRobloxErrorDialogs()

			v.waveMu.Lock()
			v.wave.CurrentAccount = rec.Username
			if attempt == 0 {
				v.wave.Phase = fmt.Sprintf("[%d/%d] Mengambil auth ticket untuk %s...", idx+1, len(req.AccountIDs), rec.Username)
			} else {
				v.wave.Phase = fmt.Sprintf("[%d/%d] Retry #%d auth ticket untuk %s...", idx+1, len(req.AccountIDs), attempt+1, rec.Username)
			}
			v.waveMu.Unlock()

			ticket, err := v.GetAuthTicket(cookie)
			if err != nil {
				v.waveMu.Lock()
				v.wave.Failed++
				v.wave.LastError = rec.Username + ": " + err.Error()
				v.waveMu.Unlock()
				if strings.Contains(err.Error(), "401") {
					v.updateCheckResult(accID, rec.Username, rec.DisplayName, rec.UserID, "dead", time.Now().Format("15:04:05"), err.Error())
				} else {
					v.updateCheckResult(accID, rec.Username, rec.DisplayName, rec.UserID, "warning", time.Now().Format("15:04:05"), err.Error())
				}
				v.engine.Log("error", "Gagal auth ticket %s: %v", rec.Username, err)
				break
			}

			params, err := BuildRobloxLaunchParams(ticket, req.PlaceID, req.JobID, req.PrivateCode)
			if err != nil {
				v.waveMu.Lock()
				v.wave.Failed++
				v.wave.LastError = err.Error()
				v.waveMu.Unlock()
				break
			}

			// Snapshot PIDs before launch
			beforePIDs := map[uint32]bool{}
			for _, c := range v.engine.ListClients() {
				beforePIDs[c.PID] = true
			}

			v.setWavePhase(fmt.Sprintf("[%d/%d] Meluncurkan %s...", idx+1, len(req.AccountIDs), rec.Username), "")
			if err := winapi.OpenProtocolURI(params.URI); err != nil {
				// Automatic fallback: launch RobloxPlayerBeta.exe / Bloxstrap / Fishstrap directly (fixes ShellExecute code 31!)
				exePath, exeKind := optimizer.FindNewestRobloxExecutable(cfg.RobloxExePath)
				if exePath != "" {
					v.engine.Log("warn", "Protokol roblox-player tidak tersedia (%v) — otomatis beralih ke peluncuran langsung: %s", err, filepath.Base(exePath))
					args := BuildDirectRobloxArgs(exeKind, ticket, params)
					if derr := winapi.LaunchExecutable(exePath, args); derr != nil {
						v.waveMu.Lock()
						v.wave.Failed++
						v.wave.LastError = derr.Error()
						v.waveMu.Unlock()
						v.engine.Log("error", "Gagal membuka Roblox (direct fallback) untuk %s: %v", rec.Username, derr)
						break
					}
				} else {
					v.waveMu.Lock()
					v.wave.Failed++
					v.wave.LastError = err.Error()
					v.waveMu.Unlock()
					v.engine.Log("error", "Gagal membuka Roblox untuk %s: %v (RobloxPlayerBeta.exe tidak ditemukan — install Roblox atau isi Path RobloxPlayerBeta.exe di Settings).", rec.Username, err)
					break
				}
			}

			v.setWavePhase(fmt.Sprintf("Menunggu proses & autentikasi %s...", rec.Username), "")

			// Wait up to 18s for new RobloxPlayerBeta PID to spawn while watching for immediate Error 403 popups
			newPID, hitErrDlg := v.waitForNewPIDOrErrorDialog(ctx, beforePIDs, 18*time.Second)
			if hitErrDlg {
				v.clearStaleRobloxCookies()
				v.bumpAdaptive403Pacing()
				if attempt+1 >= maxLaunchAttempts {
					v.waveMu.Lock()
					v.wave.Failed++
					v.wave.LastError = rec.Username + ": Authentication Failed (Error Code 403) setelah 3x percobaan"
					v.waveMu.Unlock()
					v.engine.Log("error", "[Anti-403] %s gagal %dx berturut-turut (Error Code 403) — kemungkinan rate-limit IP sementara, naikkan jeda antar-client di Settings.", rec.Username, maxLaunchAttempts)
				}
				continue
			}

			// Brief post-spawn auth watch window (default 4s) to catch RobloxPlayerBeta Error 403 MessageBox right after startup
			if newPID != 0 && v.authWatchDuration > 0 {
				watchStart := time.Now()
				postErrHit := v.watchPIDForErrorDialog(ctx, newPID, beforePIDs, v.authWatchDuration)
				watchElapsed = time.Since(watchStart)
				if postErrHit {
					v.clearStaleRobloxCookies()
					v.bumpAdaptive403Pacing()
					if attempt+1 >= maxLaunchAttempts {
						v.waveMu.Lock()
						v.wave.Failed++
						v.wave.LastError = rec.Username + ": Authentication Failed (Error Code 403) setelah 3x percobaan"
						v.waveMu.Unlock()
						v.engine.Log("error", "[Anti-403] %s gagal %dx berturut-turut (Error Code 403) — kemungkinan rate-limit IP sementara, naikkan jeda antar-client di Settings.", rec.Username, maxLaunchAttempts)
					}
					continue
				}
			}

			finalPID = newPID
			launchSucceeded = true
			break
		}

		if !launchSucceeded {
			continue
		}

		v.waveMu.Lock()
		v.wave.Completed++
		v.wave.LaunchedIDs = append(v.wave.LaunchedIDs, accID)
		v.waveMu.Unlock()

		// Record target for optional Auto-Rejoin Watchdog
		v.mu.Lock()
		v.lastTargets[accID] = DirectWaveRequest{
			AccountIDs:  []string{accID},
			PlaceID:     req.PlaceID,
			JobID:       req.JobID,
			PrivateCode: req.PrivateCode,
		}
		delete(v.disconnectedAt, accID)
		v.mu.Unlock()

		if finalPID != 0 {
			v.mu.Lock()
			v.bindings[accID] = &runtimeBinding{
				PID:         finalPID,
				LaunchedAt:  time.Now(),
				PlaceID:     req.PlaceID,
				JobID:       req.JobID,
				PrivateCode: req.PrivateCode,
				Source:      "HLM",
			}
			v.saveBindingsLocked()
			v.mu.Unlock()

			// Rename window asynchronously once Roblox finishes creating its main window (non-blocking!)
			go func(pid uint32, username string) {
				for tries := 0; tries < 10; tries++ {
					time.Sleep(3 * time.Second)
					if err := v.engine.RenamePIDWindow(pid, fmt.Sprintf("%s [PID %d]", username, pid)); err == nil {
						return
					}
				}
			}(finalPID, rec.Username)

			v.engine.Log("info", "Akun %s diluncurkan (PID %d). Booting dengan kecepatan penuh (optimasi otomatis aktif setelah %d dtk).", rec.Username, finalPID, cfg.StartupGraceSec)
		} else {
			v.engine.Log("warn", "Proses baru untuk %s belum terdeteksi dalam 18 dtk (pastikan Roblox Player terinstall & Mutex aktif sebelum Roblox dibuka).", rec.Username)
		}

		// Safe per-client delay before next account (subtracting authWatch elapsed so healthy launches stay snappy)
		if idx < len(req.AccountIDs)-1 {
			delay, label := PickRelaunchDelaySec(cfg)
			extra := v.consumeAdaptive403ExtraSec()
			if extra > 0 {
				delay += extra
				label = fmt.Sprintf("%s + %dd Anti-403", label, extra)
			}
			rem := time.Duration(delay)*time.Second - watchElapsed
			if rem < 2*time.Second {
				rem = 2 * time.Second
			}
			v.setWavePhase(fmt.Sprintf("Jeda %d dtk (%s) sebelum akun berikutnya...", delay, label), "")
			select {
			case <-ctx.Done():
				return
			case <-time.After(rem):
			}
		}
	}

	if v.tele != nil {
		v.tele.TriggerPresenceNow()
	}
	v.setWavePhase("Direct Cookie Wave-Launch selesai!", "")
	v.engine.Log("info", "Direct Cookie Wave-Launch selesai.")
}

// MarkManuallyClosed removes an account from Auto-Rejoin Watchdog when the user closes its window intentionally.
func (v *Vault) MarkManuallyClosed(pid uint32) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for accID, b := range v.bindings {
		if b.PID == pid {
			delete(v.lastTargets, accID)
			delete(v.disconnectedAt, accID)
			delete(v.bindings, accID)
		}
	}
	v.saveBindingsLocked()
}

// MarkAllManuallyClosed clears Auto-Rejoin targets when the user clicks Close All Roblox.
func (v *Vault) MarkAllManuallyClosed() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lastTargets = make(map[string]DirectWaveRequest)
	v.disconnectedAt = make(map[string]time.Time)
	v.bindings = make(map[string]*runtimeBinding)
	v.saveBindingsLocked()
}

// LookupAccountRuntime returns username, userID, and currently bound PID for an account ID.
func (v *Vault) LookupAccountRuntime(accID string) (username string, userID int64, pid uint32) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, r := range v.records {
		if r.ID == accID {
			username = r.Username
			userID = r.UserID
			break
		}
	}
	if b, ok := v.bindings[accID]; ok && b != nil {
		pid = b.PID
	}
	return username, userID, pid
}

// CloseStuckOrBanned closes all running Roblox windows whose status is Banned (600),
// NOT IN-GAME, or a log disconnect/kick error, leaving healthy in-game clients untouched.
func (v *Vault) CloseStuckOrBanned() (int, []string) {
	views, _ := v.ListWithLiveState()
	var closedNames []string
	for _, av := range views {
		if av.PID == 0 {
			continue
		}
		isProblem := av.Status == "banned" ||
			av.StatusLabel == "NOT IN-GAME" ||
			(av.Status == "warning" && av.Telemetry != nil && av.Telemetry.LogError != "")
		if !isProblem {
			continue
		}
		v.MarkManuallyClosed(av.PID)
		if err := v.engine.ClosePID(av.PID); err == nil {
			closedNames = append(closedNames, av.Username)
		}
	}
	if len(closedNames) > 0 {
		v.engine.Log("info", "Tutup Stuck/Banned: menutup %d jendela bermasalah (%s). Akun sehat tetap aman.", len(closedNames), strings.Join(closedNames, ", "))
	} else {
		v.engine.Log("info", "Tutup Stuck/Banned: tidak ada jendela Banned atau NOT IN-GAME yang perlu ditutup.")
	}
	return len(closedNames), closedNames
}

// EffectiveRecycleMinutes resolves the active scheduled auto-relaunch interval in minutes,
// supporting both the new ScheduledRecycleMinutes (e.g. 60, 180) and legacy ScheduledRecycleHours.
func EffectiveRecycleMinutes(cfg config.Config) int {
	if cfg.ScheduledRecycleMinutes > 0 {
		return cfg.ScheduledRecycleMinutes
	}
	if cfg.ScheduledRecycleHours > 0 {
		return cfg.ScheduledRecycleHours * 60
	}
	return 0
}

// PickRelaunchDelaySec computes the per-client delay in seconds using either a fixed custom value
// or a cryptographically uniform random value between RelaunchDelayMinSec and RelaunchDelayMaxSec.
func PickRelaunchDelaySec(cfg config.Config) (int, string) {
	minS := cfg.RelaunchDelayMinSec
	if minS <= 0 {
		if cfg.WaveDelaySec >= 3 {
			minS = cfg.WaveDelaySec
		} else {
			minS = 10
		}
	}
	if minS < 3 {
		minS = 3
	} else if minS > 300 {
		minS = 300
	}
	maxS := cfg.RelaunchDelayMaxSec
	if maxS < minS {
		maxS = minS
	} else if maxS > 300 {
		maxS = 300
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.RelaunchDelayMode))
	if mode == "random" && maxS > minS {
		span := maxS - minS + 1
		nBig, err := rand.Int(rand.Reader, big.NewInt(int64(span)))
		chosen := minS
		if err == nil {
			chosen = minS + int(nBig.Int64())
		}
		return chosen, fmt.Sprintf("random %d-%d dtk", minS, maxS)
	}
	return minS, fmt.Sprintf("custom %d dtk", minS)
}

func formatMinutesHuman(mins int) string {
	if mins >= 60 && mins%60 == 0 {
		return fmt.Sprintf("%d jam (%d mnt)", mins/60, mins)
	}
	return fmt.Sprintf("%d menit", mins)
}

// StartAutoRejoinLoop runs a lightweight watchdog that checks system Commit RAM alerts,
// disconnect alerts, optional leak recycling, scheduled auto-relaunch, and opt-in Auto-Rejoin.
func (v *Vault) StartAutoRejoinLoop() {
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-v.rejoinStopCh:
				return
			case <-tick.C:
				v.checkAutoRejoinTick()
			}
		}
	}()
}

func (v *Vault) StopAutoRejoinLoop() {
	select {
	case <-v.rejoinStopCh:
	default:
		close(v.rejoinStopCh)
	}
}

func (v *Vault) bumpAdaptive403Pacing() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.adaptive403ExtraSec < 15 {
		v.adaptive403ExtraSec += 5
		if v.adaptive403ExtraSec > 15 {
			v.adaptive403ExtraSec = 15
		}
	}
	v.adaptive403Remaining = 5
}

func (v *Vault) consumeAdaptive403ExtraSec() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.adaptive403Remaining <= 0 || v.adaptive403ExtraSec <= 0 {
		v.adaptive403ExtraSec = 0
		v.adaptive403Remaining = 0
		return 0
	}
	extra := v.adaptive403ExtraSec
	v.adaptive403Remaining--
	if v.adaptive403Remaining <= 0 {
		v.adaptive403ExtraSec = 0
	}
	return extra
}

func (v *Vault) checkAutoRejoinTick() {
	cfg := v.store.Get()

	// 0) Auto-dismiss blocking native Windows Roblox error popups (Error Code 403, Crash, HttpError)
	// so they never freeze an account slot or pile up on the VPS screen.
	v.SweepRobloxErrorDialogs()

	// 0b) Scheduled Safe Auto-Clean Roblox Cache (when enabled & idle)
	if cfg.AutoCleanCacheHours > 0 && !v.GetWaveStatus().Running && v.engine != nil {
		now := time.Now()
		v.mu.Lock()
		if v.lastAutoCleanCache.IsZero() {
			v.lastAutoCleanCache = now
		}
		due := now.Sub(v.lastAutoCleanCache) >= time.Duration(cfg.AutoCleanCacheHours)*time.Hour
		if due {
			v.lastAutoCleanCache = now
		}
		v.mu.Unlock()
		if due {
			eng := v.engine
			hrs := cfg.AutoCleanCacheHours
			go func() {
				rep := eng.CleanRobloxCache()
				if rep.RemovedFiles > 0 {
					eng.Log("info", "[Auto-Clean Cache %d jam] Selesai: %d file dibersihkan (%.1f MB dibebaskan).", hrs, rep.RemovedFiles, rep.FreedMB)
				}
			}()
		}
	}

	// 1) System Commit RAM High Alert (runs even if Auto-Rejoin is off)
	if cfg.NotifyOnHighRam && v.notifier != nil {
		if mem, err := winapi.GetSystemMemory(); err == nil && mem.CommitLoadPct >= 90 {
			v.notifier.SendEvent(
				"high_ram_system",
				"Peringatan Commit RAM Tinggi",
				fmt.Sprintf("Commit RAM / Pagefile mencapai **%.1f%%** (Terpakai %.1f / %.1f GB). Klik Trim RAM atau perbesar Pagefile.", mem.CommitLoadPct, float64(mem.UsedCommitMB)/1024.0, float64(mem.TotalCommitMB)/1024.0),
				0xfbbf24,
			)
		}
	}

	if !v.IsUnlocked() {
		return
	}

	views, _ := v.ListWithLiveState()
	viewByID := make(map[string]AccountView, len(views))
	for _, av := range views {
		viewByID[av.ID] = av

		// Opt-in: automatically close CONFIRMED Banned (3/3) Roblox windows to reclaim RAM
		if cfg.AutoCloseBannedEnabled && av.Status == "banned" && av.PID != 0 {
			v.MarkManuallyClosed(av.PID)
			if err := v.engine.ClosePID(av.PID); err == nil {
				v.engine.Log("warn", "Auto-Tutup Banned: menutup jendela %s (PID %d, %s) untuk menghemat RAM.", av.Username, av.PID, av.StatusLabel)
			}
		}

		// During SUSPECT BAN (1/3 or 2/3), do not spam Banned or Disconnect alerts yet; wait for 3/3 confirmation.
		if av.Status == "suspect_ban" {
			continue
		}

		if v.notifier == nil || av.Telemetry == nil || av.Telemetry.LogError == "" {
			continue
		}
		gameInfo := av.Telemetry.GameName
		if gameInfo == "" {
			gameInfo = av.Telemetry.LastLocation
		}
		if gameInfo == "" && av.Telemetry.PlaceID != "" {
			gameInfo = "Place " + av.Telemetry.PlaceID
		}
		gameLine := ""
		if gameInfo != "" {
			gameLine = fmt.Sprintf("\nGame: **%s**", gameInfo)
		}
		reasonLine := ""
		if av.Telemetry.LogErrorReason != "" {
			reasonLine = fmt.Sprintf("\nAlasan: `%s`", av.Telemetry.LogErrorReason)
		}

		// 2a) High-priority CONFIRMED Banned (3/3) alert
		if av.Status == "banned" {
			v.notifier.SendEvent(
				"banned_"+av.ID,
				"Akun Terkonfirmasi Banned 3/3 (Kode "+av.Telemetry.LogErrorCode+")",
				fmt.Sprintf("Akun **%s** terkonfirmasi **%s** setelah 2x uji relaunch! Auto-Rejoin dihentikan — siap diganti dari Stok Cloud.%s%s", av.Username, av.StatusLabel, gameLine, reasonLine),
				0xf43f5e,
			)
			continue
		}

		// 2b) Disconnect / Reconnect / Kicked alert (supports both HLM & Volt)
		if cfg.NotifyOnDisconnect {
			v.notifier.SendEvent(
				"disconnect_"+av.ID,
				"Akun Disconnect / Reconnect",
				fmt.Sprintf("Akun **%s** mengalami **%s**.%s%s", av.Username, av.Telemetry.LogError, gameLine, reasonLine),
				0xfbbf24,
			)
		}
	}

	now := time.Now()

	// 2.5) Anti-False-Ban Auto-Verify Relaunch for SUSPECT BAN (1/3 -> 2/3 -> 3/3)
	if cfg.AutoVerifySuspectBan && !cfg.ExecutorCompanionMode && !v.GetWaveStatus().Running {
		var verifyReq *DirectWaveRequest
		var verifyKillPID uint32
		var verifyName string
		var verifyUID int64
		var verifyStrike int

		v.mu.Lock()
		for accID, bs := range v.banStrikes {
			if bs == nil || bs.Strikes < 1 || bs.Strikes >= 3 {
				continue
			}
			av, ok := viewByID[accID]
			if !ok || av.Status == "dead" {
				continue
			}
			// Close the stuck ban-prompt window immediately if still open while waiting for verify timer
			if av.PID != 0 && av.Status == "suspect_ban" && bs.VerifiedCount < bs.Strikes {
				verifyKillPID = av.PID
			}
			if !bs.NextVerifyAt.IsZero() && !now.Before(bs.NextVerifyAt) && bs.VerifiedCount < bs.Strikes {
				placeID := bs.LastPlaceID
				var jobID, privCode string
				if lt, ok := v.lastTargets[accID]; ok {
					if placeID == "" {
						placeID = lt.PlaceID
					}
					jobID = lt.JobID
					privCode = lt.PrivateCode
				}
				if placeID == "" {
					placeID = cfg.DefaultPlaceID
				}
				if placeID != "" {
					bs.VerifiedCount = bs.Strikes
					verifyReq = &DirectWaveRequest{
						AccountIDs:  []string{accID},
						PlaceID:     placeID,
						JobID:       jobID,
						PrivateCode: privCode,
					}
					verifyName = av.Username
					verifyUID = av.UserID
					verifyStrike = bs.Strikes
					if av.PID != 0 {
						verifyKillPID = av.PID
					}
					break
				}
			}
		}
		v.mu.Unlock()

		if verifyKillPID != 0 {
			v.MarkManuallyClosed(verifyKillPID)
			_ = v.engine.ClosePID(verifyKillPID)
		}
		if verifyReq != nil {
			if v.tele != nil {
				v.tele.ClearAccountLogCache(verifyName, verifyUID, verifyKillPID)
			}
			v.engine.Log("warn", "Anti-False-Ban: Uji Relaunch verifikasi #%d untuk %s (SUSPECT BAN %d/3) ke Place %s...", verifyStrike, verifyName, verifyStrike, verifyReq.PlaceID)
			_ = v.StartDirectWave(*verifyReq)
			return
		}
	}

	// 3) Scheduled Periodic Cookie Check (opt-in, runs cleanly in background)
	if cfg.ScheduledCheckHours > 0 {
		v.mu.Lock()
		due := now.Sub(v.lastScheduledCheck) >= time.Duration(cfg.ScheduledCheckHours)*time.Hour
		if due {
			v.lastScheduledCheck = now
		}
		v.mu.Unlock()
		if due && !v.GetCheckStatus().Running {
			v.engine.Log("info", "Scheduled Maintenance: menjalankan Cek Cookie otomatis (jadwal setiap %d jam).", cfg.ScheduledCheckHours)
			v.CheckAll()
		}
	}

	if cfg.ExecutorCompanionMode || v.GetWaveStatus().Running {
		return
	}
	recycleMin := EffectiveRecycleMinutes(cfg)
	if !cfg.AutoRejoinEnabled && !cfg.StuckWatchdogEnabled && recycleMin <= 0 {
		return
	}

	var toRejoin *DirectWaveRequest
	var killPID uint32
	var targetName string
	var reason string
	var crashLoopAlertUser string
	var crashLoopAlertID string
	var nextDelaySec int
	var nextDelayLabel string

	fpsZeroDur := time.Duration(cfg.StuckFpsZeroMin) * time.Minute
	if fpsZeroDur < 2*time.Minute {
		fpsZeroDur = 5 * time.Minute
	}
	rateZeroDur := time.Duration(cfg.StuckRateZeroMin) * time.Minute

	const maxRestartsPerHour = 3

	v.mu.Lock()
	// Staggered Per-Client Delay: wait until nextGlobalRejoinAfter (custom fixed or random Min-Max seconds)
	// so scheduled relaunches and mass disconnects rotate smoothly client-by-client.
	if !v.nextGlobalRejoinAfter.IsZero() && now.Before(v.nextGlobalRejoinAfter) {
		v.mu.Unlock()
		return
	}

	canAutoRestart := func(accID, uname string) bool {
		hist := v.rejoinHistory[accID]
		pruned := hist[:0]
		for _, ts := range hist {
			if now.Sub(ts) < time.Hour {
				pruned = append(pruned, ts)
			}
		}
		v.rejoinHistory[accID] = pruned
		if len(pruned) >= maxRestartsPerHour {
			crashLoopAlertUser = uname
			crashLoopAlertID = accID
			return false
		}
		return true
	}

	scheduleNextDelay := func() {
		nextDelaySec, nextDelayLabel = PickRelaunchDelaySec(cfg)
		v.lastGlobalRejoinAt = now
		v.nextGlobalRejoinAfter = now.Add(time.Duration(nextDelaySec) * time.Second)
	}

	recordAutoRestart := func(accID string) {
		v.lastRejoinAt[accID] = now
		scheduleNextDelay()
		v.rejoinHistory[accID] = append(v.rejoinHistory[accID], now)
		delete(v.disconnectedAt, accID)
		delete(v.stuckSince, accID)
		delete(v.rateZeroSince, accID)
	}

	// Track oldest eligible client for Scheduled Auto-Relaunch (rotates oldest -> newest)
	var oldestSchedID string
	var oldestSchedReq DirectWaveRequest
	var oldestSchedPID uint32
	var oldestSchedName string
	var oldestSchedUptime int64

	for accID, req := range v.lastTargets {
		av, ok := viewByID[accID]
		if !ok || av.Status == "dead" || av.Status == "banned" {
			if ok && av.Status == "banned" {
				v.engine.Log("warn", "Auto-Rejoin dihentikan untuk %s: terdeteksi %s (mencegah spam rejoin ke game yang mem-ban).", av.Username, av.StatusLabel)
			}
			delete(v.lastTargets, accID)
			delete(v.disconnectedAt, accID)
			delete(v.stuckSince, accID)
			delete(v.rateZeroSince, accID)
			continue
		}
		// Let Step 2.5 Auto-Verify Suspect Ban handle suspect_ban accounts cleanly without double-rejoining.
		if av.Status == "suspect_ban" {
			continue
		}
		if last, ok := v.lastRejoinAt[accID]; ok && now.Sub(last) < 60*time.Second {
			continue
		}

		// A) Standard Auto-Rejoin: offline/crash, Roblox log error, stuck NOT IN-GAME (HLM), or RAM leak
		if cfg.AutoRejoinEnabled {
			hasLogErr := av.PID != 0 && av.Telemetry != nil && av.Telemetry.LogError != ""
			isNotInGame := av.PID != 0 && av.LaunchSource == "HLM" && av.StatusLabel == "NOT IN-GAME" && av.Status != "banned"
			hasLeak := cfg.AutoRecycleOnLeak && cfg.LeakThresholdMB > 0 && av.PID != 0 && av.UptimeSec >= 60 && av.PrivateMB > float64(cfg.LeakThresholdMB)
			isDown := (av.PID == 0 && (av.Telemetry == nil || av.Telemetry.PresenceType != 2)) || hasLogErr || isNotInGame || hasLeak
			if isDown {
				firstDown, exists := v.disconnectedAt[accID]
				if !exists {
					v.disconnectedAt[accID] = now
					continue
				}
				if now.Sub(firstDown) >= 20*time.Second {
					if !canAutoRestart(accID, av.Username) {
						continue
					}
					cp := req
					toRejoin = &cp
					if hasLogErr || isNotInGame || hasLeak {
						killPID = av.PID
					}
					targetName = av.Username
					if hasLeak {
						reason = fmt.Sprintf("RAM leak %.0f MB > %d MB", av.PrivateMB, cfg.LeakThresholdMB)
					} else if hasLogErr {
						reason = av.Telemetry.LogError
					} else if isNotInGame {
						reason = "NOT IN-GAME (stuck di menu / disconnect)"
					} else {
						reason = "offline/crash >20 dtk"
					}
					recordAutoRestart(accID)
					break
				}
				continue
			}
			delete(v.disconnectedAt, accID)
		}

		// B) Smart Stuck / Freeze / FPS-0 / Infinite Loading / Rate-0 Watchdog (HLM-launched clients only)
		if cfg.StuckWatchdogEnabled && av.PID != 0 && av.LaunchSource == "HLM" && av.UptimeSec >= 90 {
			isHung := av.Hung
			isLoadingStuck := av.Telemetry != nil && av.Telemetry.LoadingStuck
			// Only evaluate FPS=0 when a telemetry script (api/folder) is actively reporting for this account
			// and 3D Rendering is NOT intentionally disabled via Lua v4.0 (3D Render OFF may pause RenderStepped).
			isFpsZero := av.Telemetry != nil &&
				!av.Telemetry.Render3DDisabled &&
				(av.Telemetry.Source == "api" || av.Telemetry.Source == "folder") &&
				av.Telemetry.FPS == 0 && av.Telemetry.AvgFPS == 0
			if isHung || isFpsZero || isLoadingStuck {
				firstStuck, exists := v.stuckSince[accID]
				if !exists {
					v.stuckSince[accID] = now
					continue
				}
				threshold := 60 * time.Second
				stuckLabel := "window Hung / Freeze >60 dtk"
				if !isHung && isLoadingStuck {
					threshold = 20 * time.Second
					stuckLabel = "Infinite Loading Screen >120 dtk"
				} else if !isHung && isFpsZero {
					threshold = fpsZeroDur
					stuckLabel = fmt.Sprintf("FPS=0 terus-menerus >%d mnt", int(fpsZeroDur.Minutes()))
				}
				if now.Sub(firstStuck) >= threshold {
					if !canAutoRestart(accID, av.Username) {
						continue
					}
					cp := req
					toRejoin = &cp
					killPID = av.PID
					targetName = av.Username
					reason = "Smart Stuck Watchdog: " + stuckLabel
					recordAutoRestart(accID)
					break
				}
				continue
			}
			delete(v.stuckSince, accID)

			// B2) Stuck Rate-0 Watchdog: active API telemetry with Rate/jam == 0 and unchanged currency for >= StuckRateZeroMin
			if rateZeroDur >= 5*time.Minute && av.UptimeSec >= 180 && av.Telemetry != nil &&
				av.Telemetry.Source == "api" && av.Telemetry.HasCurrency {
				prevCurr, hasPrev := v.lastRateCurr[accID]
				v.lastRateCurr[accID] = av.Telemetry.Currency
				if av.Telemetry.RatePerHour <= 0 && hasPrev && av.Telemetry.Currency == prevCurr {
					firstZero, exists := v.rateZeroSince[accID]
					if !exists {
						v.rateZeroSince[accID] = now
					} else if now.Sub(firstZero) >= rateZeroDur {
						if !canAutoRestart(accID, av.Username) {
							continue
						}
						cp := req
						toRejoin = &cp
						killPID = av.PID
						targetName = av.Username
						reason = fmt.Sprintf("Smart Stuck Watchdog: Rate/jam 0 & currency macet >%d mnt", cfg.StuckRateZeroMin)
						recordAutoRestart(accID)
						break
					}
				} else {
					delete(v.rateZeroSince, accID)
				}
			} else {
				delete(v.rateZeroSince, accID)
			}
		}

		// C) Scheduled Auto-Relaunch (custom minutes, e.g. 60m / 180m — rotates oldest client first)
		if recycleMin > 0 && av.PID != 0 && av.LaunchSource == "HLM" && av.UptimeSec >= int64(recycleMin)*60 {
			if av.UptimeSec > oldestSchedUptime {
				oldestSchedID = accID
				oldestSchedReq = req
				oldestSchedPID = av.PID
				oldestSchedName = av.Username
				oldestSchedUptime = av.UptimeSec
			}
		}
	}

	if toRejoin == nil && oldestSchedID != "" {
		cp := oldestSchedReq
		toRejoin = &cp
		killPID = oldestSchedPID
		targetName = oldestSchedName
		reason = fmt.Sprintf("Auto-Relaunch Terjadwal (uptime >%s)", formatMinutesHuman(recycleMin))
		v.lastRejoinAt[oldestSchedID] = now
		scheduleNextDelay()
		delete(v.stuckSince, oldestSchedID)
		delete(v.rateZeroSince, oldestSchedID)
	}
	v.mu.Unlock()

	if crashLoopAlertUser != "" && v.notifier != nil {
		v.notifier.SendEvent(
			"crashloop_"+crashLoopAlertID,
			"Anti Crash-Loop Aktif",
			fmt.Sprintf("Akun **%s** sudah di-restart otomatis %dx dalam 1 jam terakhir. Auto-Rejoin dijeda sementara untuk mencegah crash-loop.", crashLoopAlertUser, maxRestartsPerHour),
			0xf43f5e,
		)
	}

	if toRejoin != nil {
		if killPID != 0 {
			_ = v.engine.ClosePID(killPID)
			time.Sleep(1500 * time.Millisecond)
		}
		v.engine.Log("warn", "Auto-Relaunch: %s (%s) -> meluncurkan ulang ke Place %s (jeda client berikutnya: %d dtk, %s).",
			targetName, reason, toRejoin.PlaceID, nextDelaySec, nextDelayLabel)
		if cfg.NotifyOnDisconnect && v.notifier != nil {
			v.notifier.SendEvent("rejoin_"+toRejoin.AccountIDs[0], "Auto-Relaunch Dieksekusi",
				fmt.Sprintf("Akun **%s** (%s) sedang diluncurkan ulang ke Place `%s` (jeda berikut: %d dtk).", targetName, reason, toRejoin.PlaceID, nextDelaySec), 0x38bdf8)
		}
		_ = v.StartDirectWave(*toRejoin)
	}
}

func (v *Vault) waitSystemCalm(ctx context.Context, cfg config.Config) error {
	maxCPU := float64(cfg.WaveMaxCpuPct)
	if maxCPU <= 0 {
		maxCPU = 80
	}
	maxRAM := float64(cfg.WaveMaxRamPct)
	if maxRAM <= 0 {
		maxRAM = 92
	}
	deadline := time.Now().Add(45 * time.Second)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		mem, _ := winapi.GetSystemMemory()
		cpu := winapi.GetSystemCPUPercent()
		if mem.CommitLoadPct >= maxRAM {
			return fmt.Errorf("Commit RAM penuh (%.1f%% >= %.0f%%). Klik Trim RAM atau perbesar Pagefile", mem.CommitLoadPct, maxRAM)
		}
		if cpu <= maxCPU || time.Now().After(deadline) {
			return nil
		}
		v.setWavePhase(fmt.Sprintf("Menunggu CPU tenang (%.0f%% -> <= %.0f%%)...", cpu, maxCPU), "")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (v *Vault) waitForNewPIDOrErrorDialog(ctx context.Context, before map[uint32]bool, timeout time.Duration) (uint32, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return 0, false
		}
		for _, d := range v.SweepRobloxErrorDialogs() {
			if !before[d.PID] && (d.Code == "403" || d.Code == "http") {
				return 0, true
			}
		}
		for _, c := range v.engine.ListClients() {
			if !before[c.PID] {
				return c.PID, false
			}
		}
		select {
		case <-ctx.Done():
			return 0, false
		case <-time.After(750 * time.Millisecond):
		}
	}
	return 0, false
}

func (v *Vault) watchPIDForErrorDialog(ctx context.Context, pid uint32, before map[uint32]bool, dur time.Duration) bool {
	deadline := time.Now().Add(dur)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return false
		}
		for _, d := range v.SweepRobloxErrorDialogs() {
			if d.PID == pid || (!before[d.PID] && (d.Code == "403" || d.Code == "http")) {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(750 * time.Millisecond):
		}
	}
	return false
}
