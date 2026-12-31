package cluster

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"roscale64/internal/accounts"
	"roscale64/internal/config"
	"roscale64/internal/instance"
	"roscale64/internal/notify"
	"roscale64/internal/optimizer"
	"roscale64/internal/telemetry"
	"roscale64/internal/winapi"
)

// OptimizerSummary exposes non-sensitive optimizer & telemetry settings to Cloud Hub for remote control.
type OptimizerSummary struct {
	Preset                 string `json:"preset,omitempty"`
	AutoTrimEnabled        bool   `json:"autoTrimEnabled"`
	AutoTrimSec            int    `json:"autoTrimSec"`
	LeakThresholdMB        int    `json:"leakThresholdMB"`
	AutoRecycleOnLeak       bool   `json:"autoRecycleOnLeak"`
	ScheduledRecycleHours   int    `json:"scheduledRecycleHours"`
	ScheduledRecycleMinutes int    `json:"scheduledRecycleMinutes"`
	RelaunchDelayMode       string `json:"relaunchDelayMode,omitempty"`
	RelaunchDelayMinSec     int    `json:"relaunchDelayMinSec"`
	RelaunchDelayMaxSec     int    `json:"relaunchDelayMaxSec"`
	AutoCloseBannedEnabled  bool   `json:"autoCloseBannedEnabled"`
	AutoVerifySuspectBan    bool   `json:"autoVerifySuspectBan"`
	StuckWatchdogEnabled    bool   `json:"stuckWatchdogEnabled"`
	StuckFpsZeroMin         int    `json:"stuckFpsZeroMin"`
	StuckRateZeroMin        int    `json:"stuckRateZeroMin"`
	AutoStartWindows        bool   `json:"autoStartWindows"`
	FpsCap                  int    `json:"fpsCap"`
	TelemetryProfile        string `json:"telemetryProfile,omitempty"`
	TelemetryCurrencyKey    string `json:"telemetryCurrencyKey,omitempty"`
	AutoRender3DOff         bool   `json:"autoRender3dOff"`
}

// HeartbeatPayload is sent from Worker VPS -> Master Hub every 4s.
// SECURITY: NEVER contains .ROBLOSECURITY cookies or passcodes (Zero-Cookie Network).
type HeartbeatPayload struct {
	NodeName         string                 `json:"nodeName"`
	Version          string                 `json:"version"`
	Unlocked         bool                   `json:"unlocked"`
	CpuPercent       float64                `json:"cpuPercent"`
	RamUsedGB        float64                `json:"ramUsedGB"`
	RamTotalGB       float64                `json:"ramTotalGB"`
	DiskFreeGB       float64                `json:"diskFreeGB,omitempty"`
	DiskTotalGB      float64                `json:"diskTotalGB,omitempty"`
	CommitLoadPct    float64                `json:"commitLoadPct"`
	TotalRobloxRamMB float64                `json:"totalRobloxRamMB"`
	ClientCount      int                    `json:"clientCount"`
	GhostModeActive  bool                   `json:"ghostModeActive"`
	AutoRejoin       bool                   `json:"autoRejoin"`
	OptimizerConfig  *OptimizerSummary      `json:"optimizerConfig,omitempty"`
	AccountCounts    accounts.SummaryCounts `json:"accountCounts"`
	Accounts         []accounts.AccountView `json:"accounts"`
	RecentLogs       []optimizer.LogEntry   `json:"recentLogs,omitempty"`
}

// RemoteCommand is queued by Master Hub and executed by the target Worker VPS on its next heartbeat.
type RemoteCommand struct {
	ID                 string   `json:"id"`
	Action             string   `json:"action"` // "launch", "close_pid", "close_all", "close_stuck", "trim_ram", "ghost_on", "ghost_off", "check_all", "autorejoin_on", "autorejoin_off", "arrange_windows", "restart_account", "remote_update", "set_group", "set_note", "remove_dead", "remove_accounts", "import_cookies", "replace_cookie", "verify_stock_batch", "set_optimizer", "fetch_roblox_log", "capture_screen", "sync_vault"
	AccountIDs         []string `json:"accountIds,omitempty"`
	PlaceID            string   `json:"placeId,omitempty"`
	JobID              string   `json:"jobId,omitempty"`
	PrivateCode        string   `json:"privateCode,omitempty"`
	Group              string   `json:"group,omitempty"`
	Note               string   `json:"note,omitempty"`
	PID                uint32   `json:"pid,omitempty"`
	EncryptedVaultJSON string   `json:"encryptedVaultJson,omitempty"` // Ciphertext-only vault.enc.json for E2E Vault Sync
	EncryptedCookies   string   `json:"encryptedCookies,omitempty"`   // Ephemeral AES-256-GCM encrypted cookie batch (never persisted on Hub)
	Verify             bool     `json:"verify,omitempty"`
	AutoLaunch         bool     `json:"autoLaunch,omitempty"`     // Opt-in: automatically launch account after replace_cookie
	LaunchDelaySec     int      `json:"launchDelaySec,omitempty"` // Seconds to wait before auto-launching after replace_cookie
	OptimizerJSON      string   `json:"optimizerJson,omitempty"`  // JSON patch for remote set_optimizer command
	CreatedAt          string   `json:"createdAt"`
	IssuedAt           int64    `json:"issuedAt,omitempty"`
	Nonce              string   `json:"nonce,omitempty"`
	Signature          string   `json:"signature,omitempty"`
}

type HeartbeatResponse struct {
	OK       bool                    `json:"ok"`
	HubName  string                  `json:"hubName"`
	Commands []RemoteCommand         `json:"commands,omitempty"`
	LuaSync  *telemetry.CloudLuaSync `json:"luaSync,omitempty"`
	Error    string                  `json:"error,omitempty"`
}

// NodeStatus represents one connected remote VPS / PC as seen by the Master Hub UI.
type NodeStatus struct {
	NodeName         string                 `json:"nodeName"`
	Version          string                 `json:"version"`
	Online           bool                   `json:"online"`
	Unlocked         bool                   `json:"unlocked"`
	LegacyAuth       bool                   `json:"legacyAuth,omitempty"`
	LastSeen         string                 `json:"lastSeen"`
	LastSeenSecAgo   int                    `json:"lastSeenSecAgo"`
	RemoteAddr       string                 `json:"remoteAddr,omitempty"`
	CpuPercent       float64                `json:"cpuPercent"`
	RamUsedGB        float64                `json:"ramUsedGB"`
	RamTotalGB       float64                `json:"ramTotalGB"`
	CommitLoadPct    float64                `json:"commitLoadPct"`
	TotalRobloxRamMB float64                `json:"totalRobloxRamMB"`
	ClientCount      int                    `json:"clientCount"`
	GhostModeActive  bool                   `json:"ghostModeActive"`
	AutoRejoin       bool                   `json:"autoRejoin"`
	OptimizerConfig  *OptimizerSummary      `json:"optimizerConfig,omitempty"`
	AccountCounts    accounts.SummaryCounts `json:"accountCounts"`
	Accounts         []accounts.AccountView `json:"accounts"`
	RecentLogs       []optimizer.LogEntry   `json:"recentLogs,omitempty"`
	PendingCommands  int                    `json:"pendingCommands"`
}

// ClusterSnapshot is embedded in GET /api/status for the unified multi-VPS dashboard.
type ClusterSnapshot struct {
	Mode              string       `json:"mode"` // "standalone", "hub", "worker"
	NodeName          string       `json:"nodeName"`
	BindAddr          string       `json:"bindAddr"`
	HubURL            string       `json:"hubUrl"`
	FallbackHubURL    string       `json:"fallbackHubUrl,omitempty"`
	ActiveHubURL      string       `json:"activeHubUrl,omitempty"`
	UsingFallbackHub  bool         `json:"usingFallbackHub,omitempty"`
	HasSecret         bool         `json:"hasSecret"`
	StrictHMAC        bool         `json:"strictHmac"`
	TLSEnabled        bool         `json:"tlsEnabled"`
	TLSActive         bool         `json:"tlsActive"`
	RemotePort        int          `json:"remotePort"`
	TLSFingerprint    string       `json:"tlsFingerprint,omitempty"`
	HubCertSHA256     string       `json:"hubCertSha256,omitempty"`
	RemoteURLs        []string     `json:"remoteUrls,omitempty"`
	WorkerConnected   bool         `json:"workerConnected"`
	WorkerLastSync    string       `json:"workerLastSync,omitempty"`
	WorkerLastError   string       `json:"workerLastError,omitempty"`
	Nodes             []NodeStatus `json:"nodes"`
	OnlineNodeCount   int          `json:"onlineNodeCount"`
	TotalRemoteAccts  int          `json:"totalRemoteAccounts"`
	TotalRemoteOnline int          `json:"totalRemoteOnline"`
}

type nodeEntry struct {
	payload     HeartbeatPayload
	remoteAddr  string
	lastSeenAt  time.Time
	wasOffline  bool
	legacyAuth  bool
	pendingCmds []RemoteCommand
}

type Manager struct {
	store       *config.Store
	engine      *optimizer.Engine
	vault       *accounts.Vault
	notifier    *notify.Notifier
	tele        *telemetry.Manager
	http         *http.Client
	httpPin      string
	replyHTTP    *http.Client
	replyHTTPPin string
	replayCache  *ReplayCache

	mu                sync.RWMutex
	nodes             map[string]*nodeEntry // lowercase nodeName -> entry
	workerConnected   bool
	workerLastSync    string
	workerLastErr     string
	primaryFailCount  int
	usingFallbackHub  bool
	activeHubURL      string
	fallbackTickCount int
	tlsActive         bool
	tlsPort           int
	tlsFingerprint    string
	selfUpdateFn      func() (string, error)
	stopCh            chan struct{}
}

func NewManager(store *config.Store, engine *optimizer.Engine, vault *accounts.Vault, notifier *notify.Notifier) *Manager {
	return &Manager{
		store:       store,
		engine:      engine,
		vault:       vault,
		notifier:    notifier,
		http:        NewWorkerHTTPClient("", 6*time.Second),
		replayCache: NewReplayCache(),
		nodes:       make(map[string]*nodeEntry),
		stopCh:      make(chan struct{}),
	}
}

// SetTelemetry attaches the telemetry manager so remote fetch_roblox_log can read sanitized Roblox logs.
func (m *Manager) SetTelemetry(t *telemetry.Manager) {
	m.mu.Lock()
	m.tele = t
	m.mu.Unlock()
}

// SetSelfUpdateFunc registers the verified GitHub self-update trigger used by the remote_update command.
func (m *Manager) SetSelfUpdateFunc(fn func() (string, error)) {
	m.mu.Lock()
	m.selfUpdateFn = fn
	m.mu.Unlock()
}

// SetTLSInfo records the active Remote/Cluster HTTPS listener state & certificate SHA-256 fingerprint.
func (m *Manager) SetTLSInfo(active bool, port int, fingerprint string) {
	m.mu.Lock()
	m.tlsActive = active
	m.tlsPort = port
	m.tlsFingerprint = fingerprint
	m.mu.Unlock()
}

// TLSFingerprint returns the Hub's active certificate SHA-256 fingerprint.
func (m *Manager) TLSFingerprint() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tlsFingerprint
}

func GenerateSecret() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return "hlm_" + hex.EncodeToString(b[:])
}

func newCmdID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ValidateAuth verifies the Bearer cluster secret in constant time.
func (m *Manager) ValidateAuth(authHeader string) bool {
	secret := strings.TrimSpace(m.store.Get().ClusterSecret)
	if secret == "" {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	if len(got) != len(secret) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(secret)) == 1
}

// ValidateHeartbeatRequest verifies cluster authentication with HMAC-SHA256 + anti-replay nonce.
// If ClusterStrictHMAC is false and no HMAC headers are present, falls back to Bearer-only with legacy=true.
func (m *Manager) ValidateHeartbeatRequest(authHeader, tsHeader, nonce, sigHeader string, body []byte) (legacy bool, err error) {
	cfg := m.store.Get()
	secret := strings.TrimSpace(cfg.ClusterSecret)
	if secret == "" {
		return false, fmt.Errorf("Cluster Secret belum dikonfigurasi di Hub")
	}
	hasHMAC := strings.TrimSpace(tsHeader) != "" || strings.TrimSpace(nonce) != "" || strings.TrimSpace(sigHeader) != ""
	if hasHMAC {
		if err := VerifyRequest(secret, tsHeader, nonce, sigHeader, body, m.replayCache, time.Now()); err != nil {
			return false, err
		}
		if strings.TrimSpace(authHeader) != "" && !m.ValidateAuth(authHeader) {
			return false, fmt.Errorf("Cluster Secret salah / tidak valid")
		}
		return false, nil
	}
	if cfg.ClusterStrictHMAC {
		return false, fmt.Errorf("Worker wajib memakai tanda tangan HMAC (v2.9+). Update Worker atau matikan Strict HMAC sementara")
	}
	if !m.ValidateAuth(authHeader) {
		return false, fmt.Errorf("Cluster Secret salah / tidak valid")
	}
	return true, nil
}

// HandleHeartbeat processes a Worker VPS status push and returns any queued remote commands.
func (m *Manager) HandleHeartbeat(payload HeartbeatPayload, remoteAddr string) HeartbeatResponse {
	return m.HandleHeartbeatWithMeta(payload, remoteAddr, false)
}

// HandleHeartbeatWithMeta processes a Worker VPS status push, signs queued commands with HMAC-SHA256,
// and records whether the Worker used legacy Bearer-only auth.
func (m *Manager) HandleHeartbeatWithMeta(payload HeartbeatPayload, remoteAddr string, legacyAuth bool) HeartbeatResponse {
	name := strings.TrimSpace(payload.NodeName)
	if name == "" {
		return HeartbeatResponse{OK: false, Error: "nodeName wajib diisi"}
	}
	key := strings.ToLower(name)
	cfg := m.store.Get()

	m.mu.Lock()
	entry, ok := m.nodes[key]
	if !ok {
		entry = &nodeEntry{}
		m.nodes[key] = entry
		m.engine.Log("info", "Multi-VPS Cluster: Node baru terhubung -> %s (%s)", name, remoteAddr)
	} else if entry.wasOffline {
		entry.wasOffline = false
		m.engine.Log("info", "Multi-VPS Cluster: Node %s kembali ONLINE.", name)
	}
	entry.payload = payload
	entry.remoteAddr = remoteAddr
	entry.lastSeenAt = time.Now()
	entry.legacyAuth = legacyAuth
	cmds := entry.pendingCmds
	entry.pendingCmds = nil
	m.mu.Unlock()

	if secret := strings.TrimSpace(cfg.ClusterSecret); secret != "" {
		for i := range cmds {
			SignCommand(secret, &cmds[i])
		}
	}

	return HeartbeatResponse{
		OK:       true,
		HubName:  cfg.ClusterNodeName,
		Commands: cmds,
	}
}

// QueueCommand enqueues a remote action for a specific Worker VPS node.
func (m *Manager) QueueCommand(nodeName string, cmd RemoteCommand) error {
	key := strings.ToLower(strings.TrimSpace(nodeName))
	if key == "" {
		return fmt.Errorf("nama node VPS wajib diisi")
	}
	if cmd.ID == "" {
		cmd.ID = newCmdID()
	}
	if cmd.CreatedAt == "" {
		cmd.CreatedAt = time.Now().Format("15:04:05")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.nodes[key]
	if !ok {
		return fmt.Errorf("node VPS %q tidak ditemukan / belum terhubung", nodeName)
	}
	entry.pendingCmds = append(entry.pendingCmds, cmd)
	m.engine.Log("info", "Remote Command [%s] dikirim ke VPS %s.", cmd.Action, entry.payload.NodeName)
	return nil
}

// RemoveNode removes an offline/stale node from the Hub's list.
func (m *Manager) RemoveNode(nodeName string) bool {
	key := strings.ToLower(strings.TrimSpace(nodeName))
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.nodes[key]; ok {
		delete(m.nodes, key)
		return true
	}
	return false
}

// Snapshot returns the live cluster state for GET /api/status.
func (m *Manager) Snapshot() ClusterSnapshot {
	cfg := m.store.Get()
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now()
	nodes := make([]NodeStatus, 0, len(m.nodes))
	onlineCnt := 0
	totalRemoteAcc := 0
	totalRemoteOn := 0

	for _, e := range m.nodes {
		ageSec := int(now.Sub(e.lastSeenAt).Seconds())
		if ageSec < 0 {
			ageSec = 0
		}
		online := ageSec <= 20
		if online {
			onlineCnt++
			totalRemoteOn += e.payload.AccountCounts.Running + e.payload.AccountCounts.Sleep
		}
		totalRemoteAcc += len(e.payload.Accounts)
		accts := append([]accounts.AccountView(nil), e.payload.Accounts...)
		if !online {
			// When the VPS itself goes offline, reflect that clearly on its cached accounts
			for i := range accts {
				if accts[i].Status == "running" || accts[i].Status == "sleep" {
					accts[i].Status = "warning"
					accts[i].StatusLabel = "VPS OFFLINE"
				}
			}
		}
		nodes = append(nodes, NodeStatus{
			NodeName:         e.payload.NodeName,
			Version:          e.payload.Version,
			Online:           online,
			Unlocked:         e.payload.Unlocked,
			LegacyAuth:       e.legacyAuth,
			LastSeen:         e.lastSeenAt.Format("15:04:05"),
			LastSeenSecAgo:   ageSec,
			RemoteAddr:       e.remoteAddr,
			CpuPercent:       e.payload.CpuPercent,
			RamUsedGB:        e.payload.RamUsedGB,
			RamTotalGB:       e.payload.RamTotalGB,
			CommitLoadPct:    e.payload.CommitLoadPct,
			TotalRobloxRamMB: e.payload.TotalRobloxRamMB,
			ClientCount:      e.payload.ClientCount,
			GhostModeActive:  e.payload.GhostModeActive,
			AutoRejoin:       e.payload.AutoRejoin,
			AccountCounts:    e.payload.AccountCounts,
			Accounts:         accts,
			RecentLogs:       append([]optimizer.LogEntry(nil), e.payload.RecentLogs...),
			PendingCommands:  len(e.pendingCmds),
		})
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Online != nodes[j].Online {
			return nodes[i].Online
		}
		return strings.ToLower(nodes[i].NodeName) < strings.ToLower(nodes[j].NodeName)
	})

	mode := cfg.ClusterMode
	if mode == "" {
		mode = "standalone"
	}
	rPort := m.tlsPort
	if rPort <= 0 {
		rPort = cfg.RemotePort
	}
	if rPort <= 0 {
		rPort = 17965
	}
	var remoteURLs []string
	if m.tlsActive || cfg.RemoteAccessEnabled || mode == "hub" {
		scheme := "https"
		if !m.tlsActive && !cfg.ClusterTLSEnabled {
			scheme = "http"
		}
		for _, ip := range DetectLocalIPs() {
			remoteURLs = append(remoteURLs, fmt.Sprintf("%s://%s:%d", scheme, ip, rPort))
		}
	}
	return ClusterSnapshot{
		Mode:              mode,
		NodeName:          cfg.ClusterNodeName,
		BindAddr:          cfg.ClusterBindAddr,
		HubURL:            cfg.ClusterHubURL,
		FallbackHubURL:    cfg.ClusterFallbackHubURL,
		ActiveHubURL:      m.activeHubURL,
		UsingFallbackHub:  m.usingFallbackHub,
		HasSecret:         strings.TrimSpace(cfg.ClusterSecret) != "",
		StrictHMAC:        cfg.ClusterStrictHMAC,
		TLSEnabled:        cfg.ClusterTLSEnabled,
		TLSActive:         m.tlsActive,
		RemotePort:        rPort,
		TLSFingerprint:    m.tlsFingerprint,
		HubCertSHA256:     cfg.ClusterHubCertSHA256,
		RemoteURLs:        remoteURLs,
		WorkerConnected:   m.workerConnected,
		WorkerLastSync:    m.workerLastSync,
		WorkerLastError:   m.workerLastErr,
		Nodes:             nodes,
		OnlineNodeCount:   onlineCnt,
		TotalRemoteAccts:  totalRemoteAcc,
		TotalRemoteOnline: totalRemoteOn,
	}
}

// QueueVaultSync reads the Hub's already-AES-256-GCM-encrypted vault.enc.json (ciphertext only, zero plaintext!)
// and queues it for E2E encrypted sync to the target Worker VPS.
func (m *Manager) QueueVaultSync(nodeName string) error {
	raw, err := m.vault.ReadEncryptedBackup()
	if err != nil {
		return err
	}
	return m.QueueCommand(nodeName, RemoteCommand{
		Action:             "sync_vault",
		EncryptedVaultJSON: string(raw),
	})
}

// Start launches the background loop for Worker heartbeat pushes and Hub offline node alerts.
func (m *Manager) Start() {
	go func() {
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-m.stopCh:
				return
			case <-tick.C:
				cfg := m.store.Get()
				switch cfg.ClusterMode {
				case "worker":
					m.pushHeartbeatOnce(cfg)
				case "hub":
					m.checkOfflineNodes(cfg)
				}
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

// TestWorkerConnection tests pushing one heartbeat immediately and returns any error.
func (m *Manager) TestWorkerConnection() error {
	cfg := m.store.Get()
	return m.pushHeartbeatOnce(cfg)
}

func (m *Manager) checkOfflineNodes(cfg config.Config) {
	if !cfg.NotifyOnNodeOffline || m.notifier == nil {
		return
	}
	now := time.Now()
	m.mu.Lock()
	var wentDown []string
	for _, e := range m.nodes {
		if !e.wasOffline && now.Sub(e.lastSeenAt) > 25*time.Second {
			e.wasOffline = true
			wentDown = append(wentDown, e.payload.NodeName)
		}
	}
	m.mu.Unlock()

	for _, name := range wentDown {
		m.engine.Log("error", "Multi-VPS Cluster: Node %s tidak merespons >25 detik (VPS OFFLINE)!", name)
		m.notifier.SendEvent("node_offline_"+name, "VPS Node OFFLINE", fmt.Sprintf("Node **%s** berhenti mengirim heartbeat (>25 detik).", name), 0xf87171)
	}
}

func (m *Manager) buildLocalHeartbeat(cfg config.Config) HeartbeatPayload {
	sys := m.engine.Snapshot()
	sec := m.vault.SecurityStatus()
	var accts []accounts.AccountView
	var counts accounts.SummaryCounts
	if sec.Unlocked {
		accts, counts = m.vault.ListWithLiveState()
	} else {
		accts = []accounts.AccountView{}
	}
	logs := m.engine.GetLogs()
	if len(logs) > 25 {
		logs = logs[len(logs)-25:]
	}
	nodeName := strings.TrimSpace(cfg.ClusterNodeName)
	if nodeName == "" {
		nodeName = "Worker-Node"
	}
	prof := strings.TrimSpace(cfg.TelemetryProfile)
	if prof == "" {
		prof = "auto"
	}
	return HeartbeatPayload{
		NodeName:         nodeName,
		Version:          instance.AppVersion,
		Unlocked:         sec.Unlocked,
		CpuPercent:       sys.CpuPercent,
		RamUsedGB:        float64(sys.Memory.UsedPhysMB) / 1024.0,
		RamTotalGB:       float64(sys.Memory.TotalPhysMB) / 1024.0,
		DiskFreeGB:       sys.DiskFreeGB,
		DiskTotalGB:      sys.DiskTotalGB,
		CommitLoadPct:    sys.Memory.CommitLoadPct,
		TotalRobloxRamMB: sys.TotalRobloxRamMB,
		ClientCount:      sys.ClientCount,
		GhostModeActive:  sys.GhostModeActive,
		AutoRejoin:       cfg.AutoRejoinEnabled,
		OptimizerConfig: &OptimizerSummary{
			Preset:                 cfg.Preset,
			AutoTrimEnabled:        cfg.AutoTrimEnabled,
			AutoTrimSec:            cfg.AutoTrimSec,
			LeakThresholdMB:        cfg.LeakThresholdMB,
			AutoRecycleOnLeak:       cfg.AutoRecycleOnLeak,
			ScheduledRecycleHours:   cfg.ScheduledRecycleHours,
			ScheduledRecycleMinutes: accounts.EffectiveRecycleMinutes(cfg),
			RelaunchDelayMode:       cfg.RelaunchDelayMode,
			RelaunchDelayMinSec:     cfg.RelaunchDelayMinSec,
			RelaunchDelayMaxSec:     cfg.RelaunchDelayMaxSec,
			AutoCloseBannedEnabled:  cfg.AutoCloseBannedEnabled,
			AutoVerifySuspectBan:    cfg.AutoVerifySuspectBan,
			StuckWatchdogEnabled:    cfg.StuckWatchdogEnabled,
			StuckFpsZeroMin:        cfg.StuckFpsZeroMin,
			StuckRateZeroMin:       cfg.StuckRateZeroMin,
			AutoStartWindows:       cfg.AutoStartWindows,
			FpsCap:                 cfg.FpsCap,
			TelemetryProfile:       prof,
			TelemetryCurrencyKey:   cfg.TelemetryCurrencyKey,
			AutoRender3DOff:        cfg.AutoRender3DOff,
		},
		AccountCounts: counts,
		Accounts:      accts,
		RecentLogs:    logs,
	}
}

func (m *Manager) getWorkerClient(pin string) *http.Client {
	normPin := NormalizeFingerprint(pin)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.http == nil || m.httpPin != normPin {
		m.http = NewWorkerHTTPClient(normPin, 6*time.Second)
		m.httpPin = normPin
	}
	return m.http
}

// getReplyClient returns a 30s-timeout HTTP client for heavier worker reply payloads
// (Cookie Sync, Multi-VPS Verify, Screenshots) so Cloud Run cold starts or Firestore bucket writes never timeout at 6s.
func (m *Manager) getReplyClient(pin string) *http.Client {
	normPin := NormalizeFingerprint(pin)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.replyHTTP == nil || m.replyHTTPPin != normPin {
		m.replyHTTP = NewWorkerHTTPClient(normPin, 30*time.Second)
		m.replyHTTPPin = normPin
	}
	return m.replyHTTP
}

// postSignedReplyWithRetry posts an HMAC-SHA256 signed reply to Cloud Hub with 30s timeout and 1 automatic retry on network/5xx failure.
func (m *Manager) postSignedReplyWithRetry(hubURL, endpointPath, secret, pin string, body []byte) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			time.Sleep(2 * time.Second)
		}
		ts := time.Now().Unix()
		nonce := GenerateNonce()
		sig := SignRequest(secret, ts, nonce, body)

		req, err := http.NewRequest(http.MethodPost, hubURL+endpointPath, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set(HeaderTimestamp, fmt.Sprintf("%d", ts))
		req.Header.Set(HeaderNonce, nonce)
		req.Header.Set(HeaderSignature, sig)

		resp, err := m.getReplyClient(pin).Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode >= 500 && attempt == 0 {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d dari Cloud Hub", resp.StatusCode)
			continue
		}
		return resp, nil
	}
	return nil, lastErr
}

func (m *Manager) sendHeartbeatToURL(hubURL, secret, pin string, body []byte) (HeartbeatResponse, error) {
	ts := time.Now().Unix()
	nonce := GenerateNonce()
	sig := SignRequest(secret, ts, nonce, body)

	req, err := http.NewRequest(http.MethodPost, hubURL+"/api/cluster/heartbeat", bytes.NewReader(body))
	if err != nil {
		return HeartbeatResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set(HeaderTimestamp, fmt.Sprintf("%d", ts))
	req.Header.Set(HeaderNonce, nonce)
	req.Header.Set(HeaderSignature, sig)

	resp, err := m.getWorkerClient(pin).Do(req)
	if err != nil {
		return HeartbeatResponse{}, err
	}
	defer resp.Body.Close()

	var hResp HeartbeatResponse
	_ = json.NewDecoder(resp.Body).Decode(&hResp)
	if resp.StatusCode != http.StatusOK || !hResp.OK {
		errMsg := hResp.Error
		if errMsg == "" {
			errMsg = fmt.Sprintf("HTTP %d dari Hub", resp.StatusCode)
		}
		return hResp, fmt.Errorf("%s", errMsg)
	}
	return hResp, nil
}

func (m *Manager) pushHeartbeatOnce(cfg config.Config) error {
	primaryURL := strings.TrimRight(strings.TrimSpace(cfg.ClusterHubURL), "/")
	fallbackURL := strings.TrimRight(strings.TrimSpace(cfg.ClusterFallbackHubURL), "/")
	secret := strings.TrimSpace(cfg.ClusterSecret)
	if primaryURL == "" || secret == "" {
		m.mu.Lock()
		m.workerConnected = false
		m.workerLastErr = "Hub URL atau Cluster Secret belum diisi"
		m.mu.Unlock()
		return fmt.Errorf("Hub URL atau Cluster Secret belum diisi")
	}

	payload := m.buildLocalHeartbeat(cfg)
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	m.mu.Lock()
	useFallback := m.usingFallbackHub && fallbackURL != ""
	probePrimary := false
	if useFallback {
		m.fallbackTickCount++
		if m.fallbackTickCount%3 == 0 {
			probePrimary = true
		}
	}
	m.mu.Unlock()

	var (
		hResp     HeartbeatResponse
		usedURL   string
		usedBack  bool
		sendErr   error
	)

	if !useFallback || probePrimary {
		hResp, sendErr = m.sendHeartbeatToURL(primaryURL, secret, cfg.ClusterHubCertSHA256, body)
		if sendErr == nil {
			usedURL = primaryURL
			usedBack = false
			m.mu.Lock()
			wasFallback := m.usingFallbackHub
			m.primaryFailCount = 0
			m.usingFallbackHub = false
			m.fallbackTickCount = 0
			m.mu.Unlock()
			if wasFallback {
				m.engine.Log("info", "Multi-VPS Cluster: Hub utama (%s) pulih — kembali dari Hub cadangan.", primaryURL)
			}
		} else {
			m.mu.Lock()
			m.primaryFailCount++
			fails := m.primaryFailCount
			m.mu.Unlock()
			if fallbackURL != "" && (fails >= 3 || useFallback) {
				hResp2, err2 := m.sendHeartbeatToURL(fallbackURL, secret, "", body)
				if err2 == nil {
					hResp = hResp2
					sendErr = nil
					usedURL = fallbackURL
					usedBack = true
					m.mu.Lock()
					if !m.usingFallbackHub {
						m.engine.Log("warn", "Multi-VPS Cluster: Hub utama gagal %dx — failover otomatis ke Hub cadangan (%s).", fails, fallbackURL)
					}
					m.usingFallbackHub = true
					m.mu.Unlock()
				} else {
					sendErr = fmt.Errorf("Primary (%v) & Backup (%v)", sendErr, err2)
				}
			}
		}
	} else {
		hResp, sendErr = m.sendHeartbeatToURL(fallbackURL, secret, "", body)
		if sendErr == nil {
			usedURL = fallbackURL
			usedBack = true
		}
	}

	if sendErr != nil {
		m.mu.Lock()
		m.workerConnected = false
		m.workerLastErr = sendErr.Error()
		m.mu.Unlock()
		return sendErr
	}

	m.mu.Lock()
	m.workerConnected = true
	m.workerLastSync = time.Now().Format("15:04:05")
	m.workerLastErr = ""
	m.activeHubURL = usedURL
	m.usingFallbackHub = usedBack
	m.mu.Unlock()

	if hResp.LuaSync != nil {
		telemetry.SetCloudLuaSync(*hResp.LuaSync)
	}

	now := time.Now()
	for _, cmd := range hResp.Commands {
		if cmd.Signature != "" || cfg.ClusterStrictHMAC {
			if verr := VerifyCommand(secret, cmd, m.replayCache, now); verr != nil {
				m.engine.Log("error", "Keamanan Cluster: Remote Command [%s] ditolak -> %v", cmd.Action, verr)
				continue
			}
		}
		m.executeLocalCommand(cmd)
	}
	return nil
}

func (m *Manager) executeLocalCommand(cmd RemoteCommand) {
	m.engine.Log("info", "Menerima Remote Command dari Master Hub: %s", cmd.Action)
	switch cmd.Action {
	case "launch":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Remote Launch diabaikan: brankas di node ini masih terkunci.")
			return
		}
		_ = m.vault.StartDirectWave(accounts.DirectWaveRequest{
			AccountIDs:  cmd.AccountIDs,
			PlaceID:     cmd.PlaceID,
			JobID:       cmd.JobID,
			PrivateCode: cmd.PrivateCode,
		})
	case "close_pid":
		if cmd.PID != 0 {
			m.vault.MarkManuallyClosed(cmd.PID)
			_ = m.engine.ClosePID(cmd.PID)
		}
	case "close_all":
		m.vault.MarkAllManuallyClosed()
		m.engine.CloseAllRoblox()
	case "close_stuck":
		if m.vault.IsUnlocked() {
			n, _ := m.vault.CloseStuckOrBanned()
			m.engine.Log("info", "Remote Tutup Stuck/Banned selesai (%d jendela ditutup).", n)
		}
	case "trim_ram":
		m.engine.TrimAllRAM()
	case "clean_roblox_cache":
		go m.engine.CleanRobloxCache()
	case "lua_render_off", "lua_render_on", "lua_server_hop", "lua_rejoin_same":
		if m.tele == nil || !m.vault.IsUnlocked() {
			return
		}
		luaAct := strings.TrimPrefix(cmd.Action, "lua_")
		views, _ := m.vault.ListWithLiveState()
		targetIDs := map[string]bool{}
		for _, id := range cmd.AccountIDs {
			targetIDs[id] = true
		}
		queued := 0
		for _, av := range views {
			if av.Username == "" {
				continue
			}
			if len(targetIDs) > 0 && !targetIDs[av.ID] {
				continue
			}
			if len(targetIDs) == 0 && av.Status != "running" {
				continue
			}
			if m.tele.EnqueueLuaCommand(av.Username, telemetry.LuaCommand{
				Action:  luaAct,
				PlaceID: cmd.PlaceID,
				JobID:   cmd.JobID,
			}) {
				queued++
			}
		}
		m.engine.Log("info", "Remote Lua v4.0 (%s) diantrekan untuk %d akun aktif.", luaAct, queued)
	case "ghost_on":
		m.engine.SetGhostMode(true)
	case "ghost_off":
		m.engine.SetGhostMode(false)
	case "check_all":
		if m.vault.IsUnlocked() {
			m.vault.CheckAll()
		}
	case "autorejoin_on":
		_ = m.store.Update(func(c *config.Config) { c.AutoRejoinEnabled = true })
	case "autorejoin_off":
		_ = m.store.Update(func(c *config.Config) { c.AutoRejoinEnabled = false })
	case "arrange_windows":
		mode := m.store.Get().WindowMode
		if mode == "" || mode == "keep" || mode == "ghost" {
			mode = "mini"
		}
		if n, err := m.engine.ArrangeWindows(mode); err != nil {
			m.engine.Log("warn", "Remote Tata Jendela gagal: %v", err)
		} else {
			m.engine.Log("info", "Remote Tata Jendela selesai (%d jendela disusun, mode=%s).", n, mode)
		}
	case "restart_account":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Remote Restart Akun diabaikan: brankas di node ini masih terkunci.")
			return
		}
		if len(cmd.AccountIDs) == 0 {
			return
		}
		go func(c RemoteCommand) {
			if err := m.vault.RestartAccounts(c.AccountIDs, c.PlaceID, c.JobID, c.PrivateCode); err != nil {
				m.engine.Log("warn", "Remote Restart Akun gagal: %v", err)
			}
		}(cmd)
	case "remote_update":
		m.mu.RLock()
		fn := m.selfUpdateFn
		m.mu.RUnlock()
		if fn == nil {
			m.engine.Log("warn", "Remote Update diabaikan: updater belum terdaftar.")
			return
		}
		go func() {
			m.engine.Log("info", "Remote Update diterima dari Hub — mengecek & mengunduh rilis terbaru...")
			msg, err := fn()
			if err != nil {
				m.engine.Log("error", "Remote Update gagal: %v", err)
			} else {
				m.engine.Log("info", "Remote Update: %s", msg)
			}
		}()
	case "set_group":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Remote Ubah Grup diabaikan: brankas di node ini masih terkunci.")
			return
		}
		n := m.vault.AssignAccountsGroup(cmd.AccountIDs, cmd.Group)
		m.engine.Log("info", "Remote Ubah Grup selesai (%d akun -> %q).", n, cmd.Group)
	case "set_note":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Remote Ubah Note diabaikan: brankas di node ini masih terkunci.")
			return
		}
		n := m.vault.UpdateNotesBulk(cmd.AccountIDs, cmd.Note)
		m.engine.Log("info", "Remote Ubah Note selesai (%d akun diperbarui).", n)
	case "remove_dead":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Remote Hapus Dead Cookie diabaikan: brankas di node ini masih terkunci.")
			return
		}
		n := m.vault.RemoveDeadCookies()
		m.engine.Log("warn", "Remote Hapus Dead Cookie selesai (%d akun dihapus, backup otomatis tersimpan).", n)
	case "remove_accounts":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Remote Hapus Akun diabaikan: brankas di node ini masih terkunci.")
			return
		}
		if len(cmd.AccountIDs) == 0 {
			return
		}
		n := m.vault.RemoveIDs(cmd.AccountIDs)
		m.engine.Log("warn", "Remote Hapus Akun selesai (%d akun dihapus dari brankas lokal, backup otomatis tersimpan).", n)
	case "import_cookies":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Remote Tambah Cookie diabaikan: brankas di node ini masih terkunci.")
			return
		}
		if strings.TrimSpace(cmd.EncryptedCookies) == "" {
			return
		}
		plain, err := DecryptSecretPayload(m.store.Get().ClusterSecret, cmd.EncryptedCookies)
		if err != nil {
			m.engine.Log("error", "Remote Tambah Cookie ditolak: %v", err)
			return
		}
		go func(c RemoteCommand, cookiePlain string) {
			res := m.vault.ImportCookies(cookiePlain, c.Note, c.Group, c.Verify)
			m.engine.Log("info", "Remote Tambah Cookie selesai: +%d akun ditambahkan, %d diperbarui, %d tidak valid (grup=%q).", res.Added, res.Updated, res.Invalid, c.Group)
			if !c.AutoLaunch || len(res.AccountIDs) == 0 {
				return
			}
			targetPlace := strings.TrimSpace(c.PlaceID)
			if targetPlace == "" {
				targetPlace = strings.TrimSpace(m.store.Get().DefaultPlaceID)
			}
			if targetPlace == "" {
				m.engine.Log("warn", "Smart Deploy Auto-Launch dilewati (%d akun): Place ID game belum diisi.", len(res.AccountIDs))
				return
			}
			delaySec := c.LaunchDelaySec
			if delaySec < 0 {
				delaySec = 0
			}
			if delaySec > 300 {
				delaySec = 300
			}
			if delaySec > 0 {
				time.Sleep(time.Duration(delaySec) * time.Second)
			}
			deadline := time.Now().Add(90 * time.Second)
			for m.vault.GetWaveStatus().Running && time.Now().Before(deadline) {
				time.Sleep(2 * time.Second)
			}
			if err := m.vault.StartDirectWave(accounts.DirectWaveRequest{
				AccountIDs:  res.AccountIDs,
				PlaceID:     targetPlace,
				JobID:       c.JobID,
				PrivateCode: c.PrivateCode,
			}); err != nil {
				m.engine.Log("warn", "Smart Deploy Auto-Launch gagal (%d akun): %v", len(res.AccountIDs), err)
			}
		}(cmd, plain)
	case "replace_cookie":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Remote Ganti Cookie diabaikan: brankas di node ini masih terkunci.")
			return
		}
		if len(cmd.AccountIDs) != 1 || strings.TrimSpace(cmd.EncryptedCookies) == "" {
			return
		}
		plain, err := DecryptSecretPayload(m.store.Get().ClusterSecret, cmd.EncryptedCookies)
		if err != nil {
			m.engine.Log("error", "Remote Ganti Cookie ditolak: %v", err)
			return
		}
		accID := cmd.AccountIDs[0]
		go func(c RemoteCommand, cookiePlain string) {
			res, rerr := m.vault.ReplaceCookieWithOptions(accID, cookiePlain, c.Verify, c.Note)
			if rerr != nil {
				m.engine.Log("error", "Remote Ganti Cookie gagal: %v", rerr)
				return
			}
			if !c.AutoLaunch {
				return
			}
			targetPlace := strings.TrimSpace(c.PlaceID)
			if targetPlace == "" {
				targetPlace = strings.TrimSpace(res.OldPlaceID)
			}
			if targetPlace == "" {
				targetPlace = strings.TrimSpace(m.store.Get().DefaultPlaceID)
			}
			if targetPlace == "" {
				m.engine.Log("warn", "Auto-Launch setelah Ganti Stok dilewati untuk slot %s: Place ID game tidak tersedia.", accID)
				return
			}
			delaySec := c.LaunchDelaySec
			if delaySec < 0 {
				delaySec = 0
			}
			if delaySec > 300 {
				delaySec = 300
			}
			if delaySec > 0 {
				m.engine.Log("info", "Ganti Stok + Auto-Launch: menunggu %d detik sebelum meluncurkan slot %s ke Place %s...", delaySec, accID, targetPlace)
				time.Sleep(time.Duration(delaySec) * time.Second)
			}
			// Wait gracefully if another wave is momentarily running (e.g. concurrent bulk stock replace)
			deadline := time.Now().Add(90 * time.Second)
			for m.vault.GetWaveStatus().Running && time.Now().Before(deadline) {
				time.Sleep(2 * time.Second)
			}
			if err := m.vault.StartDirectWave(accounts.DirectWaveRequest{
				AccountIDs:  []string{accID},
				PlaceID:     targetPlace,
				JobID:       c.JobID,
				PrivateCode: c.PrivateCode,
			}); err != nil {
				m.engine.Log("warn", "Auto-Launch setelah Ganti Stok gagal untuk slot %s: %v", accID, err)
			}
		}(cmd, plain)
	case "verify_stock_batch":
		if strings.TrimSpace(cmd.EncryptedCookies) == "" {
			return
		}
		plain, err := DecryptSecretPayload(m.store.Get().ClusterSecret, cmd.EncryptedCookies)
		if err != nil {
			m.engine.Log("error", "Remote Cek Stok ditolak: %v", err)
			return
		}
		go m.pushStockVerifyReply(plain)
	case "set_optimizer":
		if strings.TrimSpace(cmd.OptimizerJSON) == "" {
			return
		}
		var patch struct {
			Preset                  *string `json:"preset,omitempty"`
			AutoTrimEnabled         *bool   `json:"autoTrimEnabled,omitempty"`
			AutoTrimSec             *int    `json:"autoTrimSec,omitempty"`
			LeakThresholdMB         *int    `json:"leakThresholdMB,omitempty"`
			AutoRecycleOnLeak       *bool   `json:"autoRecycleOnLeak,omitempty"`
			ScheduledRecycleHours   *int    `json:"scheduledRecycleHours,omitempty"`
			ScheduledRecycleMinutes *int    `json:"scheduledRecycleMinutes,omitempty"`
			RelaunchDelayMode       *string `json:"relaunchDelayMode,omitempty"`
			RelaunchDelayMinSec     *int    `json:"relaunchDelayMinSec,omitempty"`
			RelaunchDelayMaxSec     *int    `json:"relaunchDelayMaxSec,omitempty"`
			AutoCloseBannedEnabled  *bool   `json:"autoCloseBannedEnabled,omitempty"`
			AutoVerifySuspectBan    *bool   `json:"autoVerifySuspectBan,omitempty"`
			StuckWatchdogEnabled    *bool   `json:"stuckWatchdogEnabled,omitempty"`
			StuckFpsZeroMin         *int    `json:"stuckFpsZeroMin,omitempty"`
			StuckRateZeroMin        *int    `json:"stuckRateZeroMin,omitempty"`
			AutoStartWindows        *bool   `json:"autoStartWindows,omitempty"`
			FpsCap                  *int    `json:"fpsCap,omitempty"`
			TelemetryProfile        *string `json:"telemetryProfile,omitempty"`
			TelemetryCurrencyKey    *string `json:"telemetryCurrencyKey,omitempty"`
			AutoRender3DOff         *bool   `json:"autoRender3dOff,omitempty"`
		}
		if err := json.Unmarshal([]byte(cmd.OptimizerJSON), &patch); err != nil {
			m.engine.Log("warn", "Remote Set Optimizer gagal parse JSON: %v", err)
			return
		}
		_ = m.store.Update(func(c *config.Config) {
			if patch.Preset != nil && strings.TrimSpace(*patch.Preset) != "" && *patch.Preset != "keep" {
				config.ApplyPreset(c, strings.TrimSpace(*patch.Preset))
			}
			if patch.AutoTrimEnabled != nil {
				c.AutoTrimEnabled = *patch.AutoTrimEnabled
			}
			if patch.AutoTrimSec != nil && *patch.AutoTrimSec >= 5 && *patch.AutoTrimSec <= 600 {
				c.AutoTrimSec = *patch.AutoTrimSec
			}
			if patch.LeakThresholdMB != nil && *patch.LeakThresholdMB >= 0 && *patch.LeakThresholdMB <= 32768 {
				c.LeakThresholdMB = *patch.LeakThresholdMB
			}
			if patch.AutoRecycleOnLeak != nil {
				c.AutoRecycleOnLeak = *patch.AutoRecycleOnLeak
			}
			if patch.ScheduledRecycleHours != nil && *patch.ScheduledRecycleHours >= 0 && *patch.ScheduledRecycleHours <= 168 {
				c.ScheduledRecycleHours = *patch.ScheduledRecycleHours
			}
			if patch.ScheduledRecycleMinutes != nil && *patch.ScheduledRecycleMinutes >= 0 && *patch.ScheduledRecycleMinutes <= 10080 {
				c.ScheduledRecycleMinutes = *patch.ScheduledRecycleMinutes
				c.ScheduledRecycleHours = 0
			}
			if patch.RelaunchDelayMode != nil {
				dm := strings.ToLower(strings.TrimSpace(*patch.RelaunchDelayMode))
				if dm == "fixed" || dm == "random" {
					c.RelaunchDelayMode = dm
				}
			}
			if patch.RelaunchDelayMinSec != nil && *patch.RelaunchDelayMinSec >= 3 && *patch.RelaunchDelayMinSec <= 300 {
				c.RelaunchDelayMinSec = *patch.RelaunchDelayMinSec
			}
			if patch.RelaunchDelayMaxSec != nil && *patch.RelaunchDelayMaxSec >= 3 && *patch.RelaunchDelayMaxSec <= 300 {
				c.RelaunchDelayMaxSec = *patch.RelaunchDelayMaxSec
			}
			if c.RelaunchDelayMaxSec > 0 && c.RelaunchDelayMaxSec < c.RelaunchDelayMinSec {
				c.RelaunchDelayMaxSec = c.RelaunchDelayMinSec
			}
			if patch.AutoCloseBannedEnabled != nil {
				c.AutoCloseBannedEnabled = *patch.AutoCloseBannedEnabled
			}
			if patch.AutoVerifySuspectBan != nil {
				c.AutoVerifySuspectBan = *patch.AutoVerifySuspectBan
			}
			if patch.StuckWatchdogEnabled != nil {
				c.StuckWatchdogEnabled = *patch.StuckWatchdogEnabled
			}
			if patch.StuckFpsZeroMin != nil && *patch.StuckFpsZeroMin >= 2 && *patch.StuckFpsZeroMin <= 120 {
				c.StuckFpsZeroMin = *patch.StuckFpsZeroMin
			}
			if patch.StuckRateZeroMin != nil && *patch.StuckRateZeroMin >= 0 && *patch.StuckRateZeroMin <= 180 {
				c.StuckRateZeroMin = *patch.StuckRateZeroMin
			}
			if patch.AutoStartWindows != nil {
				c.AutoStartWindows = *patch.AutoStartWindows
			}
			if patch.FpsCap != nil && *patch.FpsCap >= 5 && *patch.FpsCap <= 240 {
				c.FpsCap = *patch.FpsCap
			}
			if patch.TelemetryProfile != nil {
				p := strings.ToLower(strings.TrimSpace(*patch.TelemetryProfile))
				if p == "auto" || p == "raycity" || p == "universal" {
					c.TelemetryProfile = p
				}
			}
			if patch.TelemetryCurrencyKey != nil {
				c.TelemetryCurrencyKey = strings.TrimSpace(*patch.TelemetryCurrencyKey)
			}
			if patch.AutoRender3DOff != nil {
				c.AutoRender3DOff = *patch.AutoRender3DOff
			}
		})
		if patch.AutoStartWindows != nil {
			exePath, _ := os.Executable()
			if err := winapi.SetWindowsAutoStart("HLMANAGER", exePath, *patch.AutoStartWindows); err != nil {
				m.engine.Log("warn", "Remote Auto-Start Windows gagal diubah: %v", err)
			}
		}
		go func() {
			n, _ := m.engine.ApplyAll()
			cur := m.store.Get()
			m.engine.Log("info", "Remote Set Optimizer diterapkan (%d client): Preset=%s, AutoTrim=%v (%dd), Leak=%dMB, Relaunch=%dm (jeda %s %d-%dd), VerifyBan3x=%v, StuckWD=%v, AutoStart=%v.",
				n, cur.Preset, cur.AutoTrimEnabled, cur.AutoTrimSec, cur.LeakThresholdMB, accounts.EffectiveRecycleMinutes(cur), cur.RelaunchDelayMode, cur.RelaunchDelayMinSec, cur.RelaunchDelayMaxSec, cur.AutoVerifySuspectBan, cur.StuckWatchdogEnabled, cur.AutoStartWindows)
		}()
	case "fetch_roblox_log":
		m.mu.RLock()
		tele := m.tele
		m.mu.RUnlock()
		if tele == nil || !m.vault.IsUnlocked() {
			return
		}
		var accID string
		if len(cmd.AccountIDs) > 0 {
			accID = cmd.AccountIDs[0]
		}
		go m.pushRobloxLogReply(accID, cmd.PID)
	case "capture_screen":
		var accID string
		if len(cmd.AccountIDs) > 0 {
			accID = cmd.AccountIDs[0]
		}
		go m.pushScreenshotReply(accID, cmd.PID)
	case "sync_vault":
		if strings.TrimSpace(cmd.EncryptedVaultJSON) == "" {
			return
		}
		if err := m.vault.RestoreEncryptedBackup([]byte(cmd.EncryptedVaultJSON)); err != nil {
			m.engine.Log("error", "E2E Vault Sync gagal: %v", err)
		} else {
			m.engine.Log("info", "E2E Encrypted Vault Sync diterima dari Master Hub! Buka kunci dengan passcode Master.")
		}
	case "harvest_local_cookies":
		if !m.vault.IsUnlocked() {
			m.engine.Log("warn", "Sync Cookie ke Cloud dilewati: brankas lokal VPS masih terkunci.")
			return
		}
		go m.pushHarvestedCookiesReply()
	}
}

// PushEncryptedVaultToHub sends ONLY the AES-256-GCM encrypted vault.enc.json ciphertext
// to Cloud Hub's zero-knowledge relay endpoint (/api/cluster/relay-vault) for delivery to targetNodeName.
func (m *Manager) PushEncryptedVaultToHub(targetNodeName string) error {
	cfg := m.store.Get()
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.ClusterHubURL), "/")
	secret := strings.TrimSpace(cfg.ClusterSecret)
	target := strings.TrimSpace(targetNodeName)
	if hubURL == "" || secret == "" {
		return fmt.Errorf("Hub URL atau Cluster Secret belum dikonfigurasi")
	}
	if target == "" {
		return fmt.Errorf("nama node VPS tujuan wajib diisi")
	}
	if strings.EqualFold(target, strings.TrimSpace(cfg.ClusterNodeName)) {
		return fmt.Errorf("node tujuan tidak boleh sama dengan mesin ini sendiri")
	}
	rawEnc, err := m.vault.ReadEncryptedBackup()
	if err != nil {
		return fmt.Errorf("gagal membaca vault.enc.json lokal: %w", err)
	}

	payload := struct {
		SourceNodeName     string `json:"sourceNodeName"`
		TargetNodeName     string `json:"targetNodeName"`
		EncryptedVaultJSON string `json:"encryptedVaultJson"`
	}{
		SourceNodeName:     strings.TrimSpace(cfg.ClusterNodeName),
		TargetNodeName:     target,
		EncryptedVaultJSON: string(rawEnc),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	ts := time.Now().Unix()
	nonce := GenerateNonce()
	sig := SignRequest(secret, ts, nonce, body)

	req, err := http.NewRequest(http.MethodPost, hubURL+"/api/cluster/relay-vault", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set(HeaderTimestamp, fmt.Sprintf("%d", ts))
	req.Header.Set(HeaderNonce, nonce)
	req.Header.Set(HeaderSignature, sig)

	resp, err := m.getWorkerClient(cfg.ClusterHubCertSHA256).Do(req)
	if err != nil {
		return fmt.Errorf("gagal menghubungi Cloud Hub: %w", err)
	}
	defer resp.Body.Close()

	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK || !out.OK {
		if out.Error != "" {
			return fmt.Errorf("%s", out.Error)
		}
		return fmt.Errorf("Cloud Hub menolak relay vault (HTTP %d)", resp.StatusCode)
	}
	m.engine.Log("info", "Zero-Knowledge E2E Vault Sync (ciphertext AES-256-GCM) dikirim via Cloud Hub ke VPS %q.", target)
	return nil
}

// pushRobloxLogReply reads the sanitized (zero-cookie) tail of an account's Roblox log file
// and pushes it to Cloud Hub's ephemeral RAM log-reply endpoint (/api/cluster/log-reply).
func (m *Manager) pushRobloxLogReply(accID string, pid uint32) {
	m.mu.RLock()
	tele := m.tele
	activeURL := m.activeHubURL
	m.mu.RUnlock()
	if tele == nil {
		return
	}
	cfg := m.store.Get()
	hubURL := strings.TrimRight(strings.TrimSpace(activeURL), "/")
	if hubURL == "" {
		hubURL = strings.TrimRight(strings.TrimSpace(cfg.ClusterHubURL), "/")
	}
	secret := strings.TrimSpace(cfg.ClusterSecret)
	if hubURL == "" || secret == "" {
		return
	}

	var username string
	var userID int64
	var boundPID uint32
	if accID != "" {
		username, userID, boundPID = m.vault.LookupAccountRuntime(accID)
	}
	if pid == 0 {
		pid = boundPID
	}
	fileName, lines := tele.GetRawLogTail(username, userID, pid, 55)
	if lines == nil {
		lines = []string{}
	}

	nodeName := strings.TrimSpace(cfg.ClusterNodeName)
	if nodeName == "" {
		nodeName = "Worker-Node"
	}
	payload := struct {
		NodeName  string   `json:"nodeName"`
		AccountID string   `json:"accountId"`
		Username  string   `json:"username"`
		PID       uint32   `json:"pid"`
		File      string   `json:"file"`
		Lines     []string `json:"lines"`
	}{
		NodeName:  nodeName,
		AccountID: accID,
		Username:  username,
		PID:       pid,
		File:      fileName,
		Lines:     lines,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ts := time.Now().Unix()
	nonce := GenerateNonce()
	sig := SignRequest(secret, ts, nonce, body)

	req, err := http.NewRequest(http.MethodPost, hubURL+"/api/cluster/log-reply", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set(HeaderTimestamp, fmt.Sprintf("%d", ts))
	req.Header.Set(HeaderNonce, nonce)
	req.Header.Set(HeaderSignature, sig)

	resp, err := m.getWorkerClient(cfg.ClusterHubCertSHA256).Do(req)
	if err != nil {
		m.engine.Log("warn", "Remote Log Reply gagal dikirim ke Hub: %v", err)
		return
	}
	_ = resp.Body.Close()
}

// pushScreenshotReply captures an on-demand JPEG snapshot (0% idle overhead) of either
// a single Roblox window (when pid/accID is specified) or the full VPS desktop,
// and pushes it HMAC-signed to Cloud Hub's ephemeral RAM endpoint (/api/cluster/screenshot-reply).
func (m *Manager) pushScreenshotReply(accID string, pid uint32) {
	m.mu.RLock()
	activeURL := m.activeHubURL
	m.mu.RUnlock()

	cfg := m.store.Get()
	hubURL := strings.TrimRight(strings.TrimSpace(activeURL), "/")
	if hubURL == "" {
		hubURL = strings.TrimRight(strings.TrimSpace(cfg.ClusterHubURL), "/")
	}
	secret := strings.TrimSpace(cfg.ClusterSecret)
	if hubURL == "" || secret == "" {
		return
	}

	var username string
	var boundPID uint32
	if accID != "" && m.vault != nil && m.vault.IsUnlocked() {
		username, _, boundPID = m.vault.LookupAccountRuntime(accID)
	}
	if pid == 0 {
		pid = boundPID
	}

	scope := "desktop"
	targetKey := "desktop"
	var jpg []byte
	var w, h int
	var capErr error

	if pid > 0 {
		scope = "window"
		if accID != "" {
			targetKey = accID
		} else {
			targetKey = fmt.Sprintf("pid-%d", pid)
		}
		jpg, w, h, capErr = winapi.CaptureWindowByPIDJPEG(pid, 960, 68)
		if capErr == nil && len(jpg) > 260*1024 {
			jpg, w, h, capErr = winapi.CaptureWindowByPIDJPEG(pid, 800, 52)
		}
	} else if accID != "" {
		scope = "window"
		targetKey = accID
		capErr = fmt.Errorf("akun %s tidak sedang memiliki jendela Roblox aktif (PID=0)", username)
	} else {
		jpg, w, h, capErr = winapi.CaptureScreenJPEG(1280, 62)
		if capErr == nil && len(jpg) > 280*1024 {
			jpg, w, h, capErr = winapi.CaptureScreenJPEG(960, 50)
		}
	}

	nodeName := strings.TrimSpace(cfg.ClusterNodeName)
	if nodeName == "" {
		nodeName = "Worker-Node"
	}

	payload := struct {
		NodeName    string `json:"nodeName"`
		TargetKey   string `json:"targetKey"`
		AccountID   string `json:"accountId,omitempty"`
		Username    string `json:"username,omitempty"`
		PID         uint32 `json:"pid,omitempty"`
		Scope       string `json:"scope"`
		Width       int    `json:"width"`
		Height      int    `json:"height"`
		SizeBytes   int    `json:"sizeBytes"`
		ImageBase64 string `json:"imageBase64,omitempty"`
		Error       string `json:"error,omitempty"`
	}{
		NodeName:  nodeName,
		TargetKey: targetKey,
		AccountID: accID,
		Username:  username,
		PID:       pid,
		Scope:     scope,
		Width:     w,
		Height:    h,
		SizeBytes: len(jpg),
	}
	if capErr != nil {
		payload.Error = capErr.Error()
		m.engine.Log("warn", "Intip Layar (%s) gagal: %v", scope, capErr)
	} else {
		payload.ImageBase64 = base64.StdEncoding.EncodeToString(jpg)
		m.engine.Log("info", "Intip Layar (%s %dx%d, %d KB) dikirim ke Cloud Hub.", scope, w, h, len(jpg)/1024)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ts := time.Now().Unix()
	nonce := GenerateNonce()
	sig := SignRequest(secret, ts, nonce, body)

	req, err := http.NewRequest(http.MethodPost, hubURL+"/api/cluster/screenshot-reply", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set(HeaderTimestamp, fmt.Sprintf("%d", ts))
	req.Header.Set(HeaderNonce, nonce)
	req.Header.Set(HeaderSignature, sig)

	resp, err := m.getWorkerClient(cfg.ClusterHubCertSHA256).Do(req)
	if err != nil {
		m.engine.Log("warn", "Intip Layar gagal diunggah ke Hub: %v", err)
		return
	}
	_ = resp.Body.Close()
}

// pushStockVerifyReply checks a decrypted batch of Cloud Stock cookies against Roblox API from
// the local VPS IP (preventing Cloud Run rate-limits) and posts ONLY non-sensitive results
// (id, valid, username, userId, error) back to Cloud Hub via HMAC-SHA256.
func (m *Manager) pushStockVerifyReply(batchJSON string) {
	var batch struct {
		BatchID string `json:"batchId"`
		Items   []struct {
			ID     string `json:"id"`
			Cookie string `json:"cookie"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(batchJSON), &batch); err != nil || len(batch.Items) == 0 {
		m.engine.Log("warn", "Cek Stok Cloud: payload batch tidak valid atau kosong.")
		return
	}
	if len(batch.Items) > 60 {
		batch.Items = batch.Items[:60]
	}

	m.engine.Log("info", "Cek Stok Cloud: memeriksa %d cookie cadangan via Roblox API...", len(batch.Items))
	type verifyItemResult struct {
		ID       string `json:"id"`
		Valid    bool   `json:"valid"`
		Username string `json:"username,omitempty"`
		UserID   int64  `json:"userId,omitempty"`
		Error    string `json:"error,omitempty"`
	}
	results := make([]verifyItemResult, 0, len(batch.Items))
	validCnt, deadCnt := 0, 0
	for i, it := range batch.Items {
		if i > 0 {
			time.Sleep(250 * time.Millisecond)
		}
		ok, uname, uid, errMsg := m.vault.CheckRawCookie(it.Cookie)
		if ok {
			validCnt++
		} else if strings.Contains(errMsg, "401") || strings.Contains(strings.ToLower(errMsg), "tidak valid") {
			deadCnt++
		}
		results = append(results, verifyItemResult{
			ID:       it.ID,
			Valid:    ok,
			Username: uname,
			UserID:   uid,
			Error:    errMsg,
		})
	}

	m.mu.RLock()
	activeURL := m.activeHubURL
	m.mu.RUnlock()
	cfg := m.store.Get()
	hubURL := strings.TrimRight(strings.TrimSpace(activeURL), "/")
	if hubURL == "" {
		hubURL = strings.TrimRight(strings.TrimSpace(cfg.ClusterHubURL), "/")
	}
	secret := strings.TrimSpace(cfg.ClusterSecret)
	if hubURL == "" || secret == "" {
		return
	}
	nodeName := strings.TrimSpace(cfg.ClusterNodeName)
	if nodeName == "" {
		nodeName = "Worker-Node"
	}

	reply := struct {
		BatchID  string             `json:"batchId"`
		NodeName string             `json:"nodeName"`
		Results  []verifyItemResult `json:"results"`
	}{
		BatchID:  batch.BatchID,
		NodeName: nodeName,
		Results:  results,
	}
	body, err := json.Marshal(reply)
	if err != nil {
		return
	}
	resp, err := m.postSignedReplyWithRetry(hubURL, "/api/cluster/stock-verify-reply", secret, cfg.ClusterHubCertSHA256, body)
	if err != nil {
		m.engine.Log("warn", "Cek Stok Cloud gagal mengirim hasil ke Hub: %v", err)
		return
	}
	_ = resp.Body.Close()
	m.engine.Log("info", "Cek Stok Cloud selesai: %d valid, %d mati (dikirim ke Cloud Hub).", validCnt, deadCnt)
}

// pushHarvestedCookiesReply responds to an opt-in "harvest_local_cookies" command by encrypting
// local VPS cookies with AES-256-GCM (clusterSecret) and sending them via HMAC-signed POST to Cloud Hub.
func (m *Manager) pushHarvestedCookiesReply() {
	items := m.vault.ExportAllForCloudSync()
	if len(items) == 0 {
		m.engine.Log("info", "Sync Cookie ke Cloud: tidak ada cookie lokal yang perlu disinkronkan.")
		return
	}
	m.mu.RLock()
	activeURL := m.activeHubURL
	m.mu.RUnlock()
	cfg := m.store.Get()
	hubURL := strings.TrimRight(strings.TrimSpace(activeURL), "/")
	if hubURL == "" {
		hubURL = strings.TrimRight(strings.TrimSpace(cfg.ClusterHubURL), "/")
	}
	secret := strings.TrimSpace(cfg.ClusterSecret)
	if hubURL == "" || secret == "" {
		return
	}
	nodeName := strings.TrimSpace(cfg.ClusterNodeName)
	if nodeName == "" {
		nodeName = "Worker-Node"
	}

	rawJSON, err := json.Marshal(items)
	if err != nil {
		return
	}
	encPayload, err := EncryptSecretPayload(secret, string(rawJSON))
	if err != nil {
		m.engine.Log("error", "Sync Cookie ke Cloud gagal mengenkripsi payload: %v", err)
		return
	}

	reply := struct {
		NodeName         string `json:"nodeName"`
		Count            int    `json:"count"`
		EncryptedPayload string `json:"encryptedPayload"`
	}{
		NodeName:         nodeName,
		Count:            len(items),
		EncryptedPayload: encPayload,
	}
	body, err := json.Marshal(reply)
	if err != nil {
		return
	}

	resp, err := m.postSignedReplyWithRetry(hubURL, "/api/cluster/harvest-cookies-reply", secret, cfg.ClusterHubCertSHA256, body)
	if err != nil {
		m.engine.Log("warn", "Sync Cookie ke Cloud gagal mengirim ke Hub: %v", err)
		return
	}
	_ = resp.Body.Close()
	m.engine.Log("info", "Sync Cookie ke Cloud selesai: %d cookie terenkripsi AES-256-GCM dikirim ke Cloud Hub.", len(items))
}

