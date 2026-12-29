package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Config stores persistent settings for RoScale64.
type Config struct {
	Port int `json:"port"`

	// Active Optimizer Profile
	Preset             string `json:"preset"` // "balanced", "low_end", "super_kentang", "custom"
	AutoOptimize       bool   `json:"autoOptimize"`
	AutoOptimizeSec    int    `json:"autoOptimizeSec"`
	StartupGraceSec    int    `json:"startupGraceSec"` // Wait N seconds after Roblox spawns before throttling/trimming
	CpuCapEnabled      bool   `json:"cpuCapEnabled"`
	CpuCapPercent      int    `json:"cpuCapPercent"` // 1 - 100
	EcoQoSEnabled      bool   `json:"ecoQosEnabled"`
	PriorityMode       string `json:"priorityMode"` // "normal", "below_normal", "idle"
	ECorePinEnabled    bool   `json:"eCorePinEnabled"`
	AutoTrimEnabled    bool   `json:"autoTrimEnabled"`
	AutoTrimSec        int    `json:"autoTrimSec"`
	WasapiMuteEnabled  bool   `json:"wasapiMuteEnabled"`
	WindowMode         string `json:"windowMode"` // "keep", "mini", "micro", "ultra_micro", "ghost"
	AutoArrangeOnNew   bool   `json:"autoArrangeOnNew"`
	FreezeWatchdog     bool   `json:"freezeWatchdog"`
	LeakThresholdMB    int    `json:"leakThresholdMB"` // 0 = disabled, e.g. 1200 MB
	FpsCap             int    `json:"fpsCap"`          // e.g. 10, 15, 30, 60
	GraphicsQuality    int    `json:"graphicsQuality"` // 1 - 10
	GraphicsAPI        string `json:"graphicsApi"`     // "auto", "d3d11", "vulkan"
	HoldMutexOnStartup bool   `json:"holdMutexOnStartup"`

	// RAM 3.7.2 Bridge
	RAMFolder      string `json:"ramFolder"`
	RAMHost        string `json:"ramHost"`
	RAMPort        int    `json:"ramPort"`
	RAMPassword    string `json:"ramPassword"`
	WaveDelaySec   int    `json:"waveDelaySec"`
	WaveMaxCpuPct  int    `json:"waveMaxCpuPct"`
	WaveMaxRamPct  int    `json:"waveMaxRamPct"`
	WaveBatchSize  int    `json:"waveBatchSize"`
	DefaultPlaceID       string `json:"defaultPlaceId"`
	DefaultJobID         string `json:"defaultJobId"`
	TelemetryFolder      string `json:"telemetryFolder"`
	TelemetryProfile     string `json:"telemetryProfile,omitempty"`     // "auto" (default), "raycity", "universal"
	TelemetryCurrencyKey string `json:"telemetryCurrencyKey,omitempty"` // Optional custom leaderstats stat name
	AutoRender3DOff      bool   `json:"autoRender3dOff"`                // Opt-in v4.1: auto-send Lua render_off on first telemetry
	AutoLockMinutes      int    `json:"autoLockMinutes"`                // 0 = disabled
	AutoRejoinEnabled    bool   `json:"autoRejoinEnabled"`              // Opt-in auto-relaunch on unexpected crash/disconnect

	// Multi-VPS / Multi-PC Cluster Sync (Zero-Cookie Network)
	ClusterMode           string `json:"clusterMode"`                     // "standalone", "hub", "worker"
	ClusterNodeName       string `json:"clusterNodeName"`                 // Friendly machine name (e.g. PC-Utama, VPS-SG-01)
	ClusterHubURL         string `json:"clusterHubUrl"`                   // Worker -> Hub URL (e.g. https://100.x.y.z:17965)
	ClusterFallbackHubURL string `json:"clusterFallbackHubUrl,omitempty"` // Optional Backup Hub URL for Worker auto-failover
	ClusterBindAddr       string `json:"clusterBindAddr"`                 // Hub bind: "127.0.0.1" or "0.0.0.0"
	ClusterSecret         string `json:"clusterSecret"`                   // Shared secret for Hub <-> Worker HMAC + Bearer auth
	RemotePort            int    `json:"remotePort"`                      // Dedicated HTTPS port for Cluster & Remote Dashboard (default 17965)
	ClusterTLSEnabled     bool   `json:"clusterTlsEnabled"`               // Auto-generate self-signed ECDSA P-256 TLS cert on RemotePort
	ClusterHubCertSHA256  string `json:"clusterHubCertSha256,omitempty"`  // Optional SHA-256 cert fingerprint pin on Worker
	ClusterStrictHMAC     bool   `json:"clusterStrictHmac"`               // Require HMAC-SHA256 + timestamp + nonce on cluster traffic

	// Opt-in Remote Dashboard Access (HP / Laptop via Tailscale/VPN over HTTPS)
	RemoteAccessEnabled bool   `json:"remoteAccessEnabled"`
	RemotePassHash      string `json:"remotePassHash,omitempty"`
	RemotePassSalt      string `json:"remotePassSalt,omitempty"`

	// Optional Webhook Notifications (Discord + Telegram)
	DiscordWebhookURL   string `json:"discordWebhookUrl"`
	TelegramBotToken    string `json:"telegramBotToken,omitempty"`
	TelegramChatID      string `json:"telegramChatId,omitempty"`
	NotifyOnDeadCookie  bool   `json:"notifyOnDeadCookie"`
	NotifyOnDisconnect  bool   `json:"notifyOnDisconnect"`
	NotifyOnNodeOffline bool   `json:"notifyOnNodeOffline"`
	NotifyOnHighRam     bool   `json:"notifyOnHighRam"`
	AutoRecycleOnLeak   bool   `json:"autoRecycleOnLeak"`

	// Optional GitHub Releases Update Checker & App-Style Auto-Updater (v3.9+)
	UpdateGitHubRepo  string `json:"updateGitHubRepo"`
	UpdateGitHubToken string `json:"updateGitHubToken,omitempty"`
	UpdateChannel     string `json:"updateChannel,omitempty"` // "stable" (default) or "beta"
	AutoCheckUpdate   bool   `json:"autoCheckUpdate"`         // Default true: check GitHub releases on startup & every 6h
	AutoApplyUpdate   bool   `json:"autoApplyUpdate"`         // Opt-in: automatically download & apply update when idle

	// Advanced Roblox Compatibility & Executor Companion Overrides
	RobloxMutexName       string `json:"robloxMutexName,omitempty"`       // Default: ROBLOX_singletonEvent
	RobloxWindowPrefixes  string `json:"robloxWindowPrefixes,omitempty"`  // Optional comma-separated extra window prefixes
	RobloxExePath         string `json:"robloxExePath,omitempty"`         // Optional custom path to RobloxPlayerBeta.exe / Bloxstrap.exe / Fishstrap.exe
	ExecutorCompanionMode bool   `json:"executorCompanionMode,omitempty"` // Volt/Executor-safe mode: skip startup mutex & guard direct launch/auto-rejoin

	// v3.0+ Smart Stuck Watchdog, Scheduled Auto-Relaunch & Auto-Start (opt-in)
	StuckWatchdogEnabled    bool   `json:"stuckWatchdogEnabled,omitempty"`    // Auto-restart HLM clients when Hung > 60s, FPS=0, or Rate=0 continuously
	StuckFpsZeroMin         int    `json:"stuckFpsZeroMin,omitempty"`         // Minutes of continuous FPS=0 before restart (default 5)
	StuckRateZeroMin        int    `json:"stuckRateZeroMin,omitempty"`        // Minutes of continuous Rate/h=0 (unchanged currency) before restart (0 = off, e.g. 15)
	ScheduledCheckHours     int    `json:"scheduledCheckHours,omitempty"`     // Periodic auto-check cookies every N hours (0 = off)
	ScheduledRecycleHours   int    `json:"scheduledRecycleHours,omitempty"`   // Legacy hours-only rolling restart (superseded by ScheduledRecycleMinutes)
	ScheduledRecycleMinutes int    `json:"scheduledRecycleMinutes,omitempty"` // Custom scheduled auto-relaunch interval in minutes (0 = off, e.g. 60, 180)
	AutoCleanCacheHours     int    `json:"autoCleanCacheHours,omitempty"`     // Periodic safe Roblox cache clean every N hours (0 = off, e.g. 12 or 24)
	RelaunchDelayMode       string `json:"relaunchDelayMode,omitempty"`       // "fixed" or "random" delay between clients
	RelaunchDelayMinSec     int    `json:"relaunchDelayMinSec,omitempty"`     // Fixed delay or random min seconds per client (default 10)
	RelaunchDelayMaxSec     int    `json:"relaunchDelayMaxSec,omitempty"`     // Random max seconds per client (default 30)
	AutoCloseBannedEnabled  bool   `json:"autoCloseBannedEnabled,omitempty"`  // Opt-in: auto-close Roblox window if Confirmed Banned (3/3) is detected
	AutoVerifySuspectBan    bool   `json:"autoVerifySuspectBan"`              // Default true: auto-verify SUSPECT BAN (1/3 -> 2/3 -> 3/3) via 2 staggered relaunches before confirming ban
	AutoStartWindows        bool   `json:"autoStartWindows,omitempty"`        // Opt-in: auto-start HLMANAGER on Windows login (HKCU Run)
}

func Default() Config {
	host, _ := os.Hostname()
	if host == "" {
		host = "PC-Lokal"
	}
	return Config{
		Port:               17964,
		Preset:             "low_end",
		AutoOptimize:       true,
		AutoOptimizeSec:    8,
		StartupGraceSec:    25,
		CpuCapEnabled:      false,
		CpuCapPercent:      25,
		EcoQoSEnabled:      true,
		PriorityMode:       "below_normal",
		ECorePinEnabled:    false,
		AutoTrimEnabled:    true,
		AutoTrimSec:        30,
		WasapiMuteEnabled:  true,
		WindowMode:         "keep",
		AutoArrangeOnNew:   false,
		FreezeWatchdog:     false,
		LeakThresholdMB:    0,
		FpsCap:             15,
		GraphicsQuality:    1,
		GraphicsAPI:        "d3d11",
		HoldMutexOnStartup: true,

		RAMFolder:           "",
		RAMHost:             "127.0.0.1",
		RAMPort:             7963,
		RAMPassword:         "",
		WaveDelaySec:        10,
		WaveMaxCpuPct:       85,
		WaveMaxRamPct:       92,
		WaveBatchSize:       1,
		DefaultPlaceID:      "",
		DefaultJobID:        "",
		ClusterMode:         "standalone",
		ClusterNodeName:     host,
		ClusterBindAddr:     "127.0.0.1",
		RemotePort:          17965,
		ClusterTLSEnabled:   true,
		ClusterStrictHMAC:   true,
		RemoteAccessEnabled: false,
		UpdateGitHubRepo:    "pernanplanc08/HLMANAGER",
		UpdateChannel:       "stable",
		AutoCheckUpdate:     true,
		AutoApplyUpdate:     false,
		RobloxMutexName:     "ROBLOX_singletonEvent",
		NotifyOnDeadCookie:  true,
		NotifyOnNodeOffline: true,
		StuckFpsZeroMin:     5,
		RelaunchDelayMode:   "random",
		RelaunchDelayMinSec: 10,
		RelaunchDelayMaxSec: 30,
		AutoVerifySuspectBan: true,
	}
}

type Store struct {
	mu     sync.RWMutex
	saveMu sync.Mutex
	path   string
	cfg    Config
}

func NewStore(appDir string) *Store {
	s := &Store{
		path: filepath.Join(appDir, "roscale64-config.json"),
		cfg:  Default(),
	}
	_ = s.Load()
	return s
}

func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tryLoad := func(p string) (Config, error) {
		b, err := os.ReadFile(p)
		if err != nil {
			return Config{}, err
		}
		c := Default()
		if err := json.Unmarshal(b, &c); err != nil {
			return Config{}, err
		}
		return c, nil
	}
	if c, err := tryLoad(s.path); err == nil {
		s.cfg = c
		return nil
	}
	// Auto-recover from shadow backup if primary config was interrupted/truncated
	if c, err := tryLoad(s.path + ".bak"); err == nil {
		s.cfg = c
		if raw, rerr := os.ReadFile(s.path + ".bak"); rerr == nil {
			_ = os.WriteFile(s.path, raw, 0o644)
		}
		return nil
	}
	return os.ErrNotExist
}

func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Store) Update(fn func(*Config)) error {
	s.mu.Lock()
	fn(&s.cfg)
	c := s.cfg
	s.mu.Unlock()
	return s.save(c)
}

func (s *Store) Set(c Config) error {
	s.mu.Lock()
	s.cfg = c
	s.mu.Unlock()
	return s.save(c)
}

func (s *Store) save(c Config) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	_ = f.Sync()
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 8; attempt++ {
		renameErr = os.Rename(tmp, s.path)
		if renameErr == nil {
			break
		}
		time.Sleep(time.Duration(20*(attempt+1)) * time.Millisecond)
	}
	if renameErr != nil {
		if werr := os.WriteFile(s.path, b, 0o644); werr != nil {
			_ = os.Remove(tmp)
			return werr
		}
		_ = os.Remove(tmp)
	}
	_ = os.WriteFile(s.path+".bak", b, 0o644)
	return nil
}

// ApplyPreset updates fields for a named preset without clobbering RAM bridge settings.
func ApplyPreset(c *Config, name string) bool {
	switch name {
	case "balanced":
		c.Preset = "balanced"
		c.CpuCapEnabled = false
		c.CpuCapPercent = 35
		c.EcoQoSEnabled = false
		c.PriorityMode = "below_normal"
		c.AutoTrimEnabled = true
		c.AutoTrimSec = 45
		c.WasapiMuteEnabled = false
		c.WindowMode = "mini"
		c.FpsCap = 30
		c.GraphicsQuality = 1
		return true
	case "low_end":
		c.Preset = "low_end"
		c.StartupGraceSec = 25
		c.CpuCapEnabled = true
		c.CpuCapPercent = 25
		c.EcoQoSEnabled = true
		c.PriorityMode = "below_normal"
		c.AutoTrimEnabled = true
		c.AutoTrimSec = 30
		c.WasapiMuteEnabled = true
		c.WindowMode = "micro"
		c.FpsCap = 15
		c.GraphicsQuality = 1
		return true
	case "super_kentang":
		c.Preset = "super_kentang"
		c.CpuCapEnabled = true
		c.CpuCapPercent = 10
		c.EcoQoSEnabled = true
		c.PriorityMode = "idle"
		c.AutoTrimEnabled = true
		c.AutoTrimSec = 15
		c.WasapiMuteEnabled = true
		c.WindowMode = "ultra_micro"
		c.FpsCap = 10
		c.GraphicsQuality = 1
		return true
	default:
		return false
	}
}
