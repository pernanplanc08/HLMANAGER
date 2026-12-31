package optimizer

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"roscale64/internal/config"
	"roscale64/internal/winapi"
)

var (
	reRedactCookie = regexp.MustCompile(`(?i)(\.ROBLOSECURITY\s*=\s*|_\|WARNING:-DO-NOT-SHARE-THIS[^\s"'` + "`" + `]+)[^\s"'` + "`" + `;]*`)
	reRedactBearer = regexp.MustCompile(`(?i)(Bearer\s+|hlm_)[A-Za-z0-9._\-]{8,}`)
	reRedactSecret = regexp.MustCompile(`(?i)(passcode|password|token|secret)\s*[:=]\s*[^\s,;"]+`)
)

const (
	maxLogFileBytes = 2 * 1024 * 1024 // 2 MB per log file
	maxLogRotations = 2               // hlmanager.log + .1 + .2 = max 6 MB
)

// SanitizeLogMessage strips cookies, tokens, Bearer headers, and secrets before persisting logs.
func SanitizeLogMessage(msg string) string {
	s := reRedactCookie.ReplaceAllString(msg, "[REDACTED_COOKIE]")
	s = reRedactBearer.ReplaceAllString(s, "[REDACTED_TOKEN]")
	s = reRedactSecret.ReplaceAllString(s, "$1=[REDACTED]")
	return s
}

var RobloxProcessNames = []string{"RobloxPlayerBeta.exe"}

type ClientInstance struct {
	PID         uint32  `json:"pid"`
	ExeName     string  `json:"exeName"`
	FullPath    string  `json:"fullPath,omitempty"`
	WorkingMB   float64 `json:"workingMB"`
	PrivateMB   float64 `json:"privateMB"`
	Threads     uint32  `json:"threads"`
	HWND        uintptr `json:"hwnd"`
	Title       string  `json:"title"`
	Visible     bool    `json:"visible"`
	Minimized   bool    `json:"minimized"`
	Hung        bool    `json:"hung"`
	Width       int32   `json:"width"`
	Height      int32   `json:"height"`
	CpuCapped   bool    `json:"cpuCapped"`
	CpuCapPct   int     `json:"cpuCapPct"`
	EcoQoS      bool    `json:"ecoQos"`
	ECorePinned bool    `json:"eCorePinned"`
	WarmingUp   bool    `json:"warmingUp"`
}

type LogEntry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

type SystemSnapshot struct {
	IsWindows        bool                  `json:"isWindows"`
	IsAdmin          bool                  `json:"isAdmin"`
	CpuPercent       float64               `json:"cpuPercent"`
	Memory           winapi.SystemMemory   `json:"memory"`
	DiskFreeGB       float64               `json:"diskFreeGB"`
	DiskTotalGB      float64               `json:"diskTotalGB"`
	CpuTopology      winapi.CpuTopology    `json:"cpuTopology"`
	CoolMode         winapi.CoolModeBackup `json:"coolMode"`
	GhostModeActive  bool                  `json:"ghostModeActive"`
	ClientCount      int                   `json:"clientCount"`
	TotalRobloxRamMB float64               `json:"totalRobloxRamMB"`
	Clients          []ClientInstance      `json:"clients"`
	LastTrimAt       string                `json:"lastTrimAt"`
	LastKernelSweep  string                `json:"lastKernelSweep"`
	LeakRecycles     int                   `json:"leakRecycles"`
}

type pidState struct {
	jobHandle   uintptr
	cpuCapPct   int
	ecoQoS      bool
	eCorePinned bool
	hungSince   time.Time
	firstSeen   time.Time
	optimized   bool
	arranged    bool
}

type Engine struct {
	store *config.Store

	mu              sync.Mutex
	pidStates       map[uint32]*pidState
	topo            winapi.CpuTopology
	coolBackup      winapi.CoolModeBackup
	ghostModeActive bool
	lastTrimAt      time.Time
	lastKernelSweep time.Time
	lastAutoTrim    time.Time
	lastAutoClean   time.Time
	cleanInFlight   atomic.Bool
	leakRecycles    int
	logs            []LogEntry
	logFilePath     string
	maxLogBytes     int64
	stopCh          chan struct{}
}

func NewEngine(store *config.Store) *Engine {
	e := &Engine{
		store:       store,
		pidStates:   make(map[uint32]*pidState),
		topo:        winapi.DetectCpuTopology(),
		maxLogBytes: maxLogFileBytes,
		stopCh:      make(chan struct{}),
	}
	// Prime CPU sample
	_ = winapi.GetSystemCPUPercent()
	return e
}

// SetLogDir enables rotating structured file logging under <appDir>/logs/hlmanager.log.
func (e *Engine) SetLogDir(appDir string) {
	if strings.TrimSpace(appDir) == "" {
		return
	}
	logDir := filepath.Join(appDir, "logs")
	_ = os.MkdirAll(logDir, 0o755)
	e.mu.Lock()
	e.logFilePath = filepath.Join(logDir, "hlmanager.log")
	e.mu.Unlock()
}

// LogFilePath returns the active rotating log file path (or empty string if disabled).
func (e *Engine) LogFilePath() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.logFilePath
}

func (e *Engine) appendLogFileLocked(ts, level, msg string) {
	if e.logFilePath == "" {
		return
	}
	limit := e.maxLogBytes
	if limit <= 0 {
		limit = maxLogFileBytes
	}
	if st, err := os.Stat(e.logFilePath); err == nil && st.Size() >= limit {
		for i := maxLogRotations; i >= 1; i-- {
			dst := fmt.Sprintf("%s.%d", e.logFilePath, i)
			var src string
			if i == 1 {
				src = e.logFilePath
			} else {
				src = fmt.Sprintf("%s.%d", e.logFilePath, i-1)
			}
			_ = os.Remove(dst)
			_ = os.Rename(src, dst)
		}
	}
	f, err := os.OpenFile(e.logFilePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s [%s] %s\n", ts, strings.ToUpper(level), msg)
}

func (e *Engine) Log(level, format string, args ...any) {
	msg := SanitizeLogMessage(fmt.Sprintf(format, args...))
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.logs = append(e.logs, LogEntry{
		Time:    now.Format("15:04:05"),
		Level:   level,
		Message: msg,
	})
	if len(e.logs) > 200 {
		e.logs = e.logs[len(e.logs)-200:]
	}
	e.appendLogFileLocked(now.Format(time.RFC3339), level, msg)
}

func (e *Engine) GetLogs() []LogEntry {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]LogEntry, len(e.logs))
	copy(out, e.logs)
	return out
}

func (e *Engine) StartBackgroundLoop() {
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-e.stopCh:
				return
			case <-ticker.C:
				e.backgroundTick()
			}
		}
	}()
}

func (e *Engine) Stop() {
	close(e.stopCh)
	e.mu.Lock()
	defer e.mu.Unlock()
	for pid, st := range e.pidStates {
		if st.jobHandle != 0 {
			_ = winapi.UpdateJobCpuCap(st.jobHandle, 100, false)
			winapi.CloseHandle(st.jobHandle)
			st.jobHandle = 0
		}
		delete(e.pidStates, pid)
	}
	if e.coolBackup.Active {
		_ = winapi.SetCoolMode(false, 100, &e.coolBackup)
	}
}

func (e *Engine) graceDuration(cfg config.Config) time.Duration {
	sec := cfg.StartupGraceSec
	if sec <= 0 {
		sec = 25
	}
	return time.Duration(sec) * time.Second
}

func (e *Engine) IsPIDReady(pid uint32) bool {
	grace := e.graceDuration(e.store.Get())
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.pidStates[pid]
	if st == nil {
		return false
	}
	return time.Since(st.firstSeen) >= grace
}

func (e *Engine) backgroundTick() {
	cfg := e.store.Get()
	grace := e.graceDuration(cfg)
	clients := e.ListClients()

	// Clean up dead PIDs from state map
	alive := make(map[uint32]bool, len(clients))
	for _, c := range clients {
		alive[c.PID] = true
	}
	e.mu.Lock()
	for pid, st := range e.pidStates {
		if !alive[pid] {
			if st.jobHandle != 0 {
				winapi.CloseHandle(st.jobHandle)
			}
			delete(e.pidStates, pid)
		}
	}
	e.mu.Unlock()

	// v6.0.1: Autonomous Disk Watchdog runs even when 0 Roblox clients are open (and cleans asynchronously)
	e.runDiskWatchdogIfDue()

	if len(clients) == 0 {
		return
	}

	if cfg.AutoOptimize {
		newlyOptimized := 0
		for _, c := range clients {
			e.mu.Lock()
			st, exists := e.pidStates[c.PID]
			if !exists {
				st = &pidState{firstSeen: time.Now()}
				e.pidStates[c.PID] = st
			}
			age := time.Since(st.firstSeen)
			alreadyOpt := st.optimized
			e.mu.Unlock()

			// NEVER throttle or trim Roblox while it is still booting (Hyperion + D3D11 + place load).
			if age < grace {
				continue
			}

			// Safety guard: if a client is currently Not Responding while capped, temporarily lift its cap so it can recover.
			if c.Hung {
				if c.CpuCapped || c.EcoQoS {
					_ = winapi.SetProcessPriority(c.PID, winapi.PriorityNormal)
					_ = winapi.SetProcessEcoQoS(c.PID, false)
					e.mu.Lock()
					if st.jobHandle != 0 {
						_ = winapi.UpdateJobCpuCap(st.jobHandle, 100, false)
					}
					st.cpuCapPct = 0
					st.ecoQoS = false
					e.mu.Unlock()
					e.Log("warn", "PID %d Not Responding -> CPU Cap & EcoQoS dilepas sementara agar pulih.", c.PID)
				}
				continue
			}

			needsOpt := !alreadyOpt ||
				(cfg.CpuCapEnabled && (!c.CpuCapped || c.CpuCapPct != cfg.CpuCapPercent)) ||
				(!cfg.CpuCapEnabled && c.CpuCapped) ||
				(cfg.EcoQoSEnabled != c.EcoQoS) ||
				(cfg.ECorePinEnabled != c.ECorePinned)

			if needsOpt {
				_ = e.ApplyToPID(c.PID, cfg)
				e.mu.Lock()
				st.optimized = true
				e.mu.Unlock()
				if !alreadyOpt {
					newlyOptimized++
				}
			}
		}
		if newlyOptimized > 0 && cfg.WasapiMuteEnabled {
			_, _ = e.SetAudioMuteAll(true)
		}
	}

	// Independent Auto-Arrange / Auto-Grid for newly visible Roblox windows:
	// works even when AutoOptimize is OFF, and waits until c.HWND != 0 instead of firing before Roblox creates its window!
	if cfg.AutoArrangeOnNew && cfg.WindowMode != "" && cfg.WindowMode != "keep" {
		needArrangePIDs := make([]uint32, 0)
		for _, c := range clients {
			if c.HWND == 0 || c.Hung {
				continue
			}
			e.mu.Lock()
			st, exists := e.pidStates[c.PID]
			if !exists {
				st = &pidState{firstSeen: time.Now()}
				e.pidStates[c.PID] = st
			}
			age := time.Since(st.firstSeen)
			alreadyArr := st.arranged
			e.mu.Unlock()
			if !alreadyArr && age >= 3*time.Second {
				needArrangePIDs = append(needArrangePIDs, c.PID)
			}
		}
		if len(needArrangePIDs) > 0 {
			var arrangedOK bool
			if cfg.WindowMode == "ghost" {
				arrangedOK = e.SetGhostMode(true) > 0
			} else {
				n, err := e.ArrangeWindows(cfg.WindowMode)
				arrangedOK = err == nil && n > 0
			}
			if arrangedOK {
				e.mu.Lock()
				for _, pid := range needArrangePIDs {
					if st := e.pidStates[pid]; st != nil {
						st.arranged = true
					}
				}
				e.mu.Unlock()
			}
		}
	}

	// Periodic Working Set Trim (ONLY for warmed-up, responsive clients!)
	if cfg.AutoTrimEnabled && cfg.AutoTrimSec >= 5 {
		e.mu.Lock()
		due := time.Since(e.lastAutoTrim) >= time.Duration(cfg.AutoTrimSec)*time.Second
		if due {
			e.lastAutoTrim = time.Now()
		}
		e.mu.Unlock()
		if due {
			for _, c := range clients {
				if !c.Hung && e.IsPIDReady(c.PID) {
					_ = winapi.TrimWorkingSet(c.PID)
				}
			}
			e.mu.Lock()
			e.lastTrimAt = time.Now()
			e.mu.Unlock()
		}
	}

	// Leak & Freeze Watchdog
	if cfg.FreezeWatchdog || cfg.LeakThresholdMB > 0 {
		for _, c := range clients {
			if cfg.LeakThresholdMB > 0 && c.PrivateMB > float64(cfg.LeakThresholdMB) {
				e.Log("warn", "Leak Watchdog: PID %d melewati batas %.0f MB (> %d MB), menghentikan proses agar RAM aman.", c.PID, c.PrivateMB, cfg.LeakThresholdMB)
				_ = winapi.TerminatePID(c.PID)
				e.mu.Lock()
				e.leakRecycles++
				e.mu.Unlock()
				continue
			}
			if cfg.FreezeWatchdog && c.Hung {
				e.mu.Lock()
				st := e.pidStates[c.PID]
				if st == nil {
					st = &pidState{firstSeen: time.Now()}
					e.pidStates[c.PID] = st
				}
				if st.hungSince.IsZero() {
					st.hungSince = time.Now()
				}
				hungDur := time.Since(st.hungSince)
				e.mu.Unlock()
				if hungDur > 60*time.Second {
					e.Log("warn", "Anti-Freeze: PID %d Not Responding > 60 dtk -> Terminated.", c.PID)
					_ = winapi.TerminatePID(c.PID)
				}
			} else if cfg.FreezeWatchdog && !c.Hung {
				e.mu.Lock()
				if st := e.pidStates[c.PID]; st != nil {
					st.hungSince = time.Time{}
				}
				e.mu.Unlock()
			}
		}
	}

}

func (e *Engine) runDiskWatchdogIfDue() {
	// v6.0.1: Autonomous Disk Watchdog & Scheduled Roblox Cache Cleaner
	// Runs every 6h automatically, OR immediately (30m cooldown) if free C:\ disk drops below 10 GB.
	e.mu.Lock()
	sinceClean := time.Since(e.lastAutoClean)
	neverCleaned := e.lastAutoClean.IsZero()
	e.mu.Unlock()
	if !neverCleaned && sinceClean < 30*time.Minute {
		return
	}
	freeGB, totalGB := winapi.GetDiskSpaceGB(`C:\`)
	lowDisk := totalGB > 0 && freeGB < 10.0
	if lowDisk || (!neverCleaned && sinceClean >= 6*time.Hour) {
		e.mu.Lock()
		e.lastAutoClean = time.Now()
		e.mu.Unlock()
		if lowDisk {
			e.Log("warn", "Disk Watchdog: sisa ruang disk C:\\ rendah (%.1f/%.0f GB) -> membersihkan cache & log lama Roblox...", freeGB, totalGB)
		}
		go func() {
			_ = e.CleanRobloxCache()
		}()
	} else if neverCleaned {
		e.mu.Lock()
		e.lastAutoClean = time.Now()
		e.mu.Unlock()
	}
}

func (e *Engine) ListClients() []ClientInstance {
	procs, err := winapi.ListProcessesByNames(RobloxProcessNames)
	if err != nil || len(procs) == 0 {
		return []ClientInstance{}
	}
	pidMap := make(map[uint32]bool, len(procs))
	for _, p := range procs {
		pidMap[p.PID] = true
	}
	wins := winapi.EnumWindowsForPIDs(pidMap)
	winByPID := make(map[uint32]winapi.WindowInfo, len(wins))
	for _, w := range wins {
		// Prefer visible main window; NEVER let an invisible helper window overwrite a visible window!
		existing, ok := winByPID[w.PID]
		if !ok || (w.Visible && !existing.Visible) || (w.Visible == existing.Visible && w.Width > existing.Width) {
			winByPID[w.PID] = w
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	clients := make([]ClientInstance, 0, len(procs))
	for _, p := range procs {
		w := winByPID[p.PID]
		st := e.pidStates[p.PID]
		ci := ClientInstance{
			PID:       p.PID,
			ExeName:   p.ExeName,
			FullPath:  p.FullPath,
			WorkingMB: float64(p.WorkingSetB) / (1024 * 1024),
			PrivateMB: float64(p.PrivateB) / (1024 * 1024),
			Threads:   p.Threads,
			HWND:      w.HWND,
			Title:     w.Title,
			Visible:   w.Visible,
			Minimized: w.Minimized,
			Hung:      w.Hung,
			Width:     w.Width,
			Height:    w.Height,
		}
		if st != nil {
			ci.CpuCapped = st.jobHandle != 0 && st.cpuCapPct > 0 && st.cpuCapPct < 100
			ci.CpuCapPct = st.cpuCapPct
			ci.EcoQoS = st.ecoQoS
			ci.ECorePinned = st.eCorePinned
		}
		clients = append(clients, ci)
	}
	sort.Slice(clients, func(i, j int) bool { return clients[i].PID < clients[j].PID })
	return clients
}

func (e *Engine) Snapshot() SystemSnapshot {
	mem, _ := winapi.GetSystemMemory()
	freeGB, totalGB := winapi.GetDiskSpaceGB(`C:\`)
	cpu := winapi.GetSystemCPUPercent()
	clients := e.ListClients()
	totalRam := 0.0
	for _, c := range clients {
		totalRam += c.WorkingMB
	}
	e.mu.Lock()
	snap := SystemSnapshot{
		IsWindows:        winapi.IsWindows(),
		IsAdmin:          winapi.IsAdmin(),
		CpuPercent:       cpu,
		Memory:           mem,
		DiskFreeGB:       freeGB,
		DiskTotalGB:      totalGB,
		CpuTopology:      e.topo,
		CoolMode:         e.coolBackup,
		GhostModeActive:  e.ghostModeActive,
		ClientCount:      len(clients),
		TotalRobloxRamMB: totalRam,
		Clients:          clients,
		LeakRecycles:     e.leakRecycles,
	}
	if !e.lastTrimAt.IsZero() {
		snap.LastTrimAt = e.lastTrimAt.Format("15:04:05")
	}
	if !e.lastKernelSweep.IsZero() {
		snap.LastKernelSweep = e.lastKernelSweep.Format("15:04:05")
	}
	e.mu.Unlock()
	return snap
}

func priorityValue(mode string) uint32 {
	switch mode {
	case "idle":
		return winapi.PriorityIdle
	case "below_normal":
		return winapi.PriorityBelowNormal
	default:
		return winapi.PriorityNormal
	}
}

func (e *Engine) ApplyToPID(pid uint32, cfg config.Config) error {
	e.mu.Lock()
	st, ok := e.pidStates[pid]
	if !ok {
		st = &pidState{firstSeen: time.Now()}
		e.pidStates[pid] = st
	}
	quarantineIDs := e.topo.QuarantineIDs
	e.mu.Unlock()

	// 1. Process Priority
	_ = winapi.SetProcessPriority(pid, priorityValue(cfg.PriorityMode))

	// 2. EcoQoS (Efficiency Mode)
	if err := winapi.SetProcessEcoQoS(pid, cfg.EcoQoSEnabled); err == nil {
		e.mu.Lock()
		st.ecoQoS = cfg.EcoQoSEnabled
		e.mu.Unlock()
	}

	// 3. Job Object CPU Hard-Cap
	e.mu.Lock()
	hJob := st.jobHandle
	e.mu.Unlock()
	if cfg.CpuCapEnabled && cfg.CpuCapPercent >= 1 && cfg.CpuCapPercent < 100 {
		if hJob == 0 {
			if newJob, err := winapi.CreateAndCapJobObject(pid, cfg.CpuCapPercent); err == nil {
				e.mu.Lock()
				st.jobHandle = newJob
				st.cpuCapPct = cfg.CpuCapPercent
				e.mu.Unlock()
			}
		} else {
			if err := winapi.UpdateJobCpuCap(hJob, cfg.CpuCapPercent, true); err == nil {
				e.mu.Lock()
				st.cpuCapPct = cfg.CpuCapPercent
				e.mu.Unlock()
			}
		}
	} else if hJob != 0 {
		_ = winapi.UpdateJobCpuCap(hJob, 100, false)
		e.mu.Lock()
		st.cpuCapPct = 0
		e.mu.Unlock()
	}

	// 4. E-Core / Core Quarantine Pinning
	if cfg.ECorePinEnabled && len(quarantineIDs) > 0 {
		if err := winapi.SetProcessCpuSets(pid, quarantineIDs); err == nil {
			e.mu.Lock()
			st.eCorePinned = true
			e.mu.Unlock()
		}
	} else if st.eCorePinned {
		_ = winapi.SetProcessCpuSets(pid, nil)
		e.mu.Lock()
		st.eCorePinned = false
		e.mu.Unlock()
	}

	return nil
}

func (e *Engine) ApplyAll() (int, error) {
	cfg := e.store.Get()
	clients := e.ListClients()
	for _, c := range clients {
		_ = e.ApplyToPID(c.PID, cfg)
	}
	if cfg.WasapiMuteEnabled && len(clients) > 0 {
		_, _ = e.SetAudioMuteAll(true)
	}
	e.Log("info", "Optimizer diterapkan ke %d client Roblox (CPU Cap: %v %d%%, EcoQoS: %v, Priority: %s).",
		len(clients), cfg.CpuCapEnabled, cfg.CpuCapPercent, cfg.EcoQoSEnabled, cfg.PriorityMode)
	return len(clients), nil
}

func (e *Engine) RestoreAllProcesses() int {
	clients := e.ListClients()
	for _, c := range clients {
		_ = winapi.SetProcessPriority(c.PID, winapi.PriorityNormal)
		_ = winapi.SetProcessEcoQoS(c.PID, false)
		_ = winapi.SetProcessCpuSets(c.PID, nil)
		e.mu.Lock()
		if st := e.pidStates[c.PID]; st != nil {
			if st.jobHandle != 0 {
				_ = winapi.UpdateJobCpuCap(st.jobHandle, 100, false)
			}
			st.cpuCapPct = 0
			st.ecoQoS = false
			st.eCorePinned = false
		}
		e.mu.Unlock()
	}
	_, _ = e.SetAudioMuteAll(false)
	e.Log("info", "Pengaturan CPU/Prioritas/Audio dikembalikan ke Normal untuk %d client.", len(clients))
	return len(clients)
}

func (e *Engine) TrimAllRAM() (int, float64) {
	clients := e.ListClients()
	beforeMB := 0.0
	trimmed := 0
	for _, c := range clients {
		beforeMB += c.WorkingMB
		if err := winapi.TrimWorkingSet(c.PID); err == nil {
			trimmed++
		}
	}
	afterClients := e.ListClients()
	afterMB := 0.0
	for _, c := range afterClients {
		afterMB += c.WorkingMB
	}
	saved := beforeMB - afterMB
	if saved < 0 {
		saved = 0
	}
	e.mu.Lock()
	e.lastTrimAt = time.Now()
	e.mu.Unlock()
	if trimmed > 0 {
		e.Log("info", "Trim RAM selesai pada %d client (Working Set lega ~%.1f MB).", trimmed, saved)
	}
	return trimmed, saved
}

func (e *Engine) TrimPID(pid uint32) error {
	err := winapi.TrimWorkingSet(pid)
	if err == nil {
		e.Log("info", "Trim RAM berhasil untuk PID %d.", pid)
	}
	return err
}

func (e *Engine) KernelRamSweep(purgeStandby bool) (savedCombineMB float64, standbyOK bool, err error) {
	trimmed, trimSaved := e.TrimAllRAM()
	if !winapi.IsAdmin() {
		e.Log("warn", "Trim RAM selesai (%d client, ~%.1f MB). Jalankan sebagai Administrator untuk membuka Kernel Page Combining & Standby Sweep.", trimmed, trimSaved)
		return 0, false, fmt.Errorf("membutuhkan hak Administrator untuk Kernel Page Combining & Standby Sweep (Working Set Trim biasa tetap berhasil: %.1f MB)", trimSaved)
	}
	combMB, combErr := winapi.KernelPageCombining()
	var sbErr error
	if purgeStandby {
		sbErr = winapi.KernelPurgeStandby(false)
	}
	e.mu.Lock()
	e.lastKernelSweep = time.Now()
	e.mu.Unlock()

	if combErr != nil && sbErr != nil {
		return combMB, false, fmt.Errorf("PageCombining: %v; Standby: %v", combErr, sbErr)
	}
	e.Log("info", "Kernel RAM Sweep selesai: Deduplikasi Page Combining %.1f MB + Trim %.1f MB (Standby Sweep: %v).", combMB, trimSaved, sbErr == nil && purgeStandby)
	return combMB, sbErr == nil && purgeStandby, nil
}

func (e *Engine) SetCoolMode(enable bool, maxCpuPct uint32) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	err := winapi.SetCoolMode(enable, maxCpuPct, &e.coolBackup)
	if err != nil {
		return err
	}
	if enable {
		go e.Log("info", "Mode Dingin aktif: CPU Turbo Boost dimatikan & Max CPU dibatasi ke %d%%.", e.coolBackup.MaxCpuPct)
	} else {
		go e.Log("info", "Mode Dingin dimatikan: CPU Turbo Boost & Power Plan dikembalikan ke pengaturan asli.")
	}
	return nil
}

func (e *Engine) SetAudioMuteAll(mute bool) (int, error) {
	clients := e.ListClients()
	pids := make(map[uint32]bool, len(clients))
	for _, c := range clients {
		pids[c.PID] = true
	}
	n, err := winapi.SetAudioMuteForPIDs(pids, mute)
	if err == nil && n > 0 {
		action := "dibisukan"
		if !mute {
			action = "diaktifkan kembali"
		}
		e.Log("info", "WASAPI Audio: %d sesi Roblox %s.", n, action)
	}
	return n, err
}

func (e *Engine) CloseAllRoblox() int {
	clients := e.ListClients()
	killed := 0
	for _, c := range clients {
		if err := winapi.TerminatePID(c.PID); err == nil {
			killed++
		}
	}
	e.Log("warn", "Close All: %d proses RobloxPlayerBeta.exe ditutup.", killed)
	return killed
}

func (e *Engine) ClosePID(pid uint32) error {
	err := winapi.TerminatePID(pid)
	if err == nil {
		e.Log("warn", "PID %d ditutup.", pid)
	}
	return err
}
