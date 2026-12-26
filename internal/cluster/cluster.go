package cluster

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"roscale64/internal/accounts"
	"roscale64/internal/config"
	"roscale64/internal/instance"
	"roscale64/internal/notify"
	"roscale64/internal/optimizer"
)

// HeartbeatPayload is sent from Worker VPS -> Master Hub every 4s.
// SECURITY: NEVER contains .ROBLOSECURITY cookies or passcodes (Zero-Cookie Network).
type HeartbeatPayload struct {
	NodeName         string                 `json:"nodeName"`
	Version          string                 `json:"version"`
	Unlocked         bool                   `json:"unlocked"`
	CpuPercent       float64                `json:"cpuPercent"`
	RamUsedGB        float64                `json:"ramUsedGB"`
	RamTotalGB       float64                `json:"ramTotalGB"`
	CommitLoadPct    float64                `json:"commitLoadPct"`
	TotalRobloxRamMB float64                `json:"totalRobloxRamMB"`
	ClientCount      int                    `json:"clientCount"`
	GhostModeActive  bool                   `json:"ghostModeActive"`
	AutoRejoin       bool                   `json:"autoRejoin"`
	AccountCounts    accounts.SummaryCounts `json:"accountCounts"`
	Accounts         []accounts.AccountView `json:"accounts"`
	RecentLogs       []optimizer.LogEntry   `json:"recentLogs,omitempty"`
}

// RemoteCommand is queued by Master Hub and executed by the target Worker VPS on its next heartbeat.
type RemoteCommand struct {
	ID                 string   `json:"id"`
	Action             string   `json:"action"` // "launch", "close_pid", "close_all", "trim_ram", "ghost_on", "ghost_off", "check_all", "autorejoin_on", "autorejoin_off", "sync_vault"
	AccountIDs         []string `json:"accountIds,omitempty"`
	PlaceID            string   `json:"placeId,omitempty"`
	JobID              string   `json:"jobId,omitempty"`
	PrivateCode        string   `json:"privateCode,omitempty"`
	PID                uint32   `json:"pid,omitempty"`
	EncryptedVaultJSON string   `json:"encryptedVaultJson,omitempty"` // Ciphertext-only vault.enc.json for E2E Vault Sync
	CreatedAt          string   `json:"createdAt"`
}

type HeartbeatResponse struct {
	OK       bool            `json:"ok"`
	HubName  string          `json:"hubName"`
	Commands []RemoteCommand `json:"commands,omitempty"`
	Error    string          `json:"error,omitempty"`
}

// NodeStatus represents one connected remote VPS / PC as seen by the Master Hub UI.
type NodeStatus struct {
	NodeName         string                 `json:"nodeName"`
	Version          string                 `json:"version"`
	Online           bool                   `json:"online"`
	Unlocked         bool                   `json:"unlocked"`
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
	HasSecret         bool         `json:"hasSecret"`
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
	pendingCmds []RemoteCommand
}

type Manager struct {
	store    *config.Store
	engine   *optimizer.Engine
	vault    *accounts.Vault
	notifier *notify.Notifier
	http     *http.Client

	mu              sync.RWMutex
	nodes           map[string]*nodeEntry // lowercase nodeName -> entry
	workerConnected bool
	workerLastSync  string
	workerLastErr   string
	stopCh          chan struct{}
}

func NewManager(store *config.Store, engine *optimizer.Engine, vault *accounts.Vault, notifier *notify.Notifier) *Manager {
	return &Manager{
		store:    store,
		engine:   engine,
		vault:    vault,
		notifier: notifier,
		http:     &http.Client{Timeout: 6 * time.Second},
		nodes:    make(map[string]*nodeEntry),
		stopCh:   make(chan struct{}),
	}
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

// HandleHeartbeat processes a Worker VPS status push and returns any queued remote commands.
func (m *Manager) HandleHeartbeat(payload HeartbeatPayload, remoteAddr string) HeartbeatResponse {
	name := strings.TrimSpace(payload.NodeName)
	if name == "" {
		return HeartbeatResponse{OK: false, Error: "nodeName wajib diisi"}
	}
	key := strings.ToLower(name)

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
	cmds := entry.pendingCmds
	entry.pendingCmds = nil
	m.mu.Unlock()

	return HeartbeatResponse{
		OK:       true,
		HubName:  m.store.Get().ClusterNodeName,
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
	return ClusterSnapshot{
		Mode:              mode,
		NodeName:          cfg.ClusterNodeName,
		BindAddr:          cfg.ClusterBindAddr,
		HubURL:            cfg.ClusterHubURL,
		HasSecret:         strings.TrimSpace(cfg.ClusterSecret) != "",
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
	return HeartbeatPayload{
		NodeName:         nodeName,
		Version:          instance.AppVersion,
		Unlocked:         sec.Unlocked,
		CpuPercent:       sys.CpuPercent,
		RamUsedGB:        float64(sys.Memory.UsedPhysMB) / 1024.0,
		RamTotalGB:       float64(sys.Memory.TotalPhysMB) / 1024.0,
		CommitLoadPct:    sys.Memory.CommitLoadPct,
		TotalRobloxRamMB: sys.TotalRobloxRamMB,
		ClientCount:      sys.ClientCount,
		GhostModeActive:  sys.GhostModeActive,
		AutoRejoin:       cfg.AutoRejoinEnabled,
		AccountCounts:    counts,
		Accounts:         accts,
		RecentLogs:       logs,
	}
}

func (m *Manager) pushHeartbeatOnce(cfg config.Config) error {
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.ClusterHubURL), "/")
	secret := strings.TrimSpace(cfg.ClusterSecret)
	if hubURL == "" || secret == "" {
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
	req, err := http.NewRequest(http.MethodPost, hubURL+"/api/cluster/heartbeat", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)

	resp, err := m.http.Do(req)
	if err != nil {
		m.mu.Lock()
		m.workerConnected = false
		m.workerLastErr = err.Error()
		m.mu.Unlock()
		return err
	}
	defer resp.Body.Close()

	var hResp HeartbeatResponse
	_ = json.NewDecoder(resp.Body).Decode(&hResp)
	if resp.StatusCode != http.StatusOK || !hResp.OK {
		errMsg := hResp.Error
		if errMsg == "" {
			errMsg = fmt.Sprintf("HTTP %d dari Hub", resp.StatusCode)
		}
		m.mu.Lock()
		m.workerConnected = false
		m.workerLastErr = errMsg
		m.mu.Unlock()
		return fmt.Errorf("%s", errMsg)
	}

	m.mu.Lock()
	m.workerConnected = true
	m.workerLastSync = time.Now().Format("15:04:05")
	m.workerLastErr = ""
	m.mu.Unlock()

	for _, cmd := range hResp.Commands {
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
	case "trim_ram":
		m.engine.TrimAllRAM()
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
	case "sync_vault":
		if strings.TrimSpace(cmd.EncryptedVaultJSON) == "" {
			return
		}
		if err := m.vault.RestoreEncryptedBackup([]byte(cmd.EncryptedVaultJSON)); err != nil {
			m.engine.Log("error", "E2E Vault Sync gagal: %v", err)
		} else {
			m.engine.Log("info", "E2E Encrypted Vault Sync diterima dari Master Hub! Buka kunci dengan passcode Master.")
		}
	}
}
