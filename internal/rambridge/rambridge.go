package rambridge

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"roscale64/internal/config"
	"roscale64/internal/optimizer"
	"roscale64/internal/winapi"
)

type RAMStatus struct {
	Connected       bool     `json:"connected"`
	BaseURL         string   `json:"baseUrl"`
	AccountCount    int      `json:"accountCount"`
	Accounts        []string `json:"accounts"`
	Error           string   `json:"error,omitempty"`
	IniPath         string   `json:"iniPath,omitempty"`
	IniWebEnabled   bool     `json:"iniWebEnabled"`
	IniLaunchAllow  bool     `json:"iniLaunchAllow"`
	IniGetAccAllow  bool     `json:"iniGetAccAllow"`
}

type WaveStatus struct {
	Running         bool     `json:"running"`
	Total           int      `json:"total"`
	Completed       int      `json:"completed"`
	Failed          int      `json:"failed"`
	CurrentAccount  string   `json:"currentAccount"`
	Phase           string   `json:"phase"`
	LastError       string   `json:"lastError,omitempty"`
	LaunchedList    []string `json:"launchedList"`
}

type Bridge struct {
	store  *config.Store
	engine *optimizer.Engine
	client *http.Client

	mu     sync.Mutex
	wave   WaveStatus
	cancel context.CancelFunc
}

func NewBridge(store *config.Store, engine *optimizer.Engine) *Bridge {
	return &Bridge{
		store:  store,
		engine: engine,
		client: &http.Client{Timeout: 8 * time.Second},
	}
}

func (b *Bridge) baseURL() string {
	cfg := b.store.Get()
	host := strings.TrimSpace(cfg.RAMHost)
	if host == "" {
		host = "127.0.0.1"
	}
	port := cfg.RAMPort
	if port <= 0 {
		port = 7963
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}

// CheckStatus queries RAM 3.7.2 WebServer (/GetAccounts) and inspects RAMSettings.ini if folder is set.
func (b *Bridge) CheckStatus() RAMStatus {
	cfg := b.store.Get()
	st := RAMStatus{
		BaseURL: b.baseURL(),
	}

	if cfg.RAMFolder != "" {
		iniPath := filepath.Join(cfg.RAMFolder, "RAMSettings.ini")
		if raw, err := os.ReadFile(iniPath); err == nil {
			st.IniPath = iniPath
			text := string(raw)
			st.IniWebEnabled = strings.Contains(strings.ToLower(text), "enablewebserver=true")
			st.IniGetAccAllow = strings.Contains(strings.ToLower(text), "allowgetaccounts=true")
			st.IniLaunchAllow = strings.Contains(strings.ToLower(text), "allowlaunchaccount=true")
		}
	}

	reqURL := st.BaseURL + "/GetAccounts"
	if cfg.RAMPassword != "" {
		reqURL += "?Password=" + url.QueryEscape(cfg.RAMPassword)
	}
	resp, err := b.client.Get(reqURL)
	if err != nil {
		st.Error = fmt.Sprintf("Tidak dapat terhubung ke RAM WebServer (%s). Pastikan RAM 3.7.2 terbuka & EnableWebServer=true di RAMSettings.ini.", st.BaseURL)
		return st
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	body := strings.TrimSpace(string(bodyBytes))
	if resp.StatusCode != http.StatusOK {
		st.Error = fmt.Sprintf("RAM WebServer merespons HTTP %d: %s (pastikan AllowGetAccounts=true di RAMSettings.ini)", resp.StatusCode, body)
		return st
	}

	st.Connected = true
	if body != "" {
		// RAM 3.7.2 /GetAccounts returns comma-separated or newline-separated account usernames
		sep := ","
		if strings.Contains(body, "\n") {
			sep = "\n"
		}
		for _, part := range strings.Split(body, sep) {
			name := strings.TrimSpace(strings.Trim(part, `"'[]`))
			if name != "" {
				st.Accounts = append(st.Accounts, name)
			}
		}
		st.AccountCount = len(st.Accounts)
	}
	return st
}

// EnableRAMWebServerInIni safely backs up RAMSettings.ini and sets EnableWebServer/AllowGetAccounts/AllowLaunchAccount to true.
func (b *Bridge) EnableRAMWebServerInIni(ramFolder string) (string, error) {
	ramFolder = strings.TrimSpace(ramFolder)
	if ramFolder == "" {
		return "", fmt.Errorf("masukkan path folder Roblox Account Manager terlebih dahulu")
	}
	iniPath := filepath.Join(ramFolder, "RAMSettings.ini")
	raw, err := os.ReadFile(iniPath)
	if err != nil {
		return "", fmt.Errorf("RAMSettings.ini tidak ditemukan di %s", ramFolder)
	}

	backupPath := iniPath + ".roscale64.bak"
	if _, err := os.Stat(backupPath); os.IsNotExist(err) {
		_ = os.WriteFile(backupPath, raw, 0o644)
	}

	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	targets := map[string]string{
		"enablewebserver":    "EnableWebServer=true",
		"allowgetaccounts":   "AllowGetAccounts=true",
		"allowlaunchaccount": "AllowLaunchAccount=true",
	}
	found := map[string]bool{}
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		eq := strings.Index(trim, "=")
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(trim[:eq]))
		if replacement, ok := targets[k]; ok {
			lines[i] = replacement
			found[k] = true
		}
	}
	// If any key wasn't present, append cleanly
	for k, repl := range targets {
		if !found[k] {
			lines = append(lines, repl)
		}
	}

	out := strings.Join(lines, "\r\n")
	if err := os.WriteFile(iniPath, []byte(out), 0o644); err != nil {
		return "", err
	}
	_ = b.store.Update(func(c *config.Config) {
		c.RAMFolder = ramFolder
	})
	b.engine.Log("info", "RAMSettings.ini diperbarui (EnableWebServer, AllowGetAccounts, AllowLaunchAccount = true). Restart Roblox Account Manager 1x agar aktif.")
	return iniPath, nil
}

func (b *Bridge) GetWaveStatus() WaveStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := b.wave
	cp.LaunchedList = append([]string(nil), b.wave.LaunchedList...)
	return cp
}

func (b *Bridge) CancelWave() {
	b.mu.Lock()
	cancel := b.cancel
	b.mu.Unlock()
	if cancel != nil {
		cancel()
		b.engine.Log("warn", "Smart Wave-Launch dibatalkan oleh pengguna.")
	}
}

type WaveRequest struct {
	Accounts []string `json:"accounts"`
	PlaceID  string   `json:"placeId"`
	JobID    string   `json:"jobId"`
}

func (b *Bridge) StartWaveLaunch(req WaveRequest) error {
	if len(req.Accounts) == 0 {
		return fmt.Errorf("pilih minimal 1 akun untuk Wave-Launch")
	}
	if strings.TrimSpace(req.PlaceID) == "" {
		return fmt.Errorf("Place ID wajib diisi")
	}

	b.mu.Lock()
	if b.wave.Running {
		b.mu.Unlock()
		return fmt.Errorf("Smart Wave-Launch sedang berjalan")
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.wave = WaveStatus{
		Running:      true,
		Total:        len(req.Accounts),
		Phase:        "Memulai antrean Smart Wave-Launch...",
		LaunchedList: []string{},
	}
	b.mu.Unlock()

	_ = b.store.Update(func(c *config.Config) {
		c.DefaultPlaceID = strings.TrimSpace(req.PlaceID)
		c.DefaultJobID = strings.TrimSpace(req.JobID)
	})

	go b.runWave(ctx, req)
	return nil
}

func (b *Bridge) runWave(ctx context.Context, req WaveRequest) {
	defer func() {
		b.mu.Lock()
		b.wave.Running = false
		b.wave.CurrentAccount = ""
		if b.wave.Phase == "" || strings.HasPrefix(b.wave.Phase, "Menunggu") || strings.HasPrefix(b.wave.Phase, "Meluncurkan") {
			b.wave.Phase = "Selesai"
		}
		b.cancel = nil
		b.mu.Unlock()
	}()

	b.engine.Log("info", "Smart Wave-Launch dimulai untuk %d akun (PlaceID: %s).", len(req.Accounts), req.PlaceID)

	for idx, acc := range req.Accounts {
		if ctx.Err() != nil {
			b.setPhase("Dibatalkan", "")
			return
		}
		cfg := b.store.Get()

		// 1. Wait until system CPU & Commit RAM are healthy before launching next wave
		if idx > 0 {
			if err := b.waitSystemCalm(ctx, cfg); err != nil {
				b.setPhase("Dihentikan demi keamanan sistem", err.Error())
				b.engine.Log("warn", "Wave-Launch dihentikan sebelum akun %s: %v", acc, err)
				return
			}
		}

		b.mu.Lock()
		b.wave.CurrentAccount = acc
		b.wave.Phase = fmt.Sprintf("Meluncurkan akun %d/%d: %s...", idx+1, len(req.Accounts), acc)
		b.mu.Unlock()

		// Snapshot existing PIDs before launch
		beforePIDs := map[uint32]bool{}
		for _, c := range b.engine.ListClients() {
			beforePIDs[c.PID] = true
		}

		// 2. Trigger RAM 3.7.2 WebServer /LaunchAccount
		if err := b.callRAMLaunch(acc, req.PlaceID, req.JobID, cfg.RAMPassword); err != nil {
			b.mu.Lock()
			b.wave.Failed++
			b.wave.LastError = err.Error()
			b.mu.Unlock()
			b.engine.Log("error", "Gagal launch akun %s via RAM: %v", acc, err)
			continue
		}

		b.mu.Lock()
		b.wave.Completed++
		b.wave.LaunchedList = append(b.wave.LaunchedList, acc)
		b.wave.Phase = fmt.Sprintf("Menunggu jendela %s siap & menerapkan optimizer...", acc)
		b.mu.Unlock()

		// 3. Wait up to 20s for new RobloxPlayerBeta PID to appear, then optimize immediately
		newPID := b.waitForNewPID(ctx, beforePIDs, 20*time.Second)
		if newPID != 0 {
			_ = b.engine.ApplyToPID(newPID, cfg)
			_ = b.engine.TrimPID(newPID)
			if cfg.WasapiMuteEnabled {
				_, _ = b.engine.SetAudioMuteAll(true)
			}
			// Rename window with account name once HWND appears
			for tries := 0; tries < 8; tries++ {
				if err := b.engine.RenamePIDWindow(newPID, fmt.Sprintf("%s [PID %d]", acc, newPID)); err == nil {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(1 * time.Second):
				}
			}
			if cfg.WindowMode != "" && cfg.WindowMode != "keep" {
				if cfg.WindowMode == "ghost" {
					_ = b.engine.SetGhostMode(true)
				} else {
					_, _ = b.engine.ArrangeWindows(cfg.WindowMode)
				}
			}
			b.engine.Log("info", "Akun %s aktif (PID %d) & langsung dioptimasi.", acc, newPID)
		}

		// 4. Safe cooldown delay before next account
		if idx < len(req.Accounts)-1 {
			delay := cfg.WaveDelaySec
			if delay < 3 {
				delay = 3
			}
			b.setPhase(fmt.Sprintf("Jeda aman %d dtk sebelum akun berikutnya...", delay), "")
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(delay) * time.Second):
			}
		}
	}

	b.setPhase("Smart Wave-Launch selesai!", "")
	b.engine.Log("info", "Smart Wave-Launch selesai untuk %d akun.", len(req.Accounts))
}

func (b *Bridge) setPhase(phase, errMsg string) {
	b.mu.Lock()
	b.wave.Phase = phase
	if errMsg != "" {
		b.wave.LastError = errMsg
	}
	b.mu.Unlock()
}

func (b *Bridge) waitSystemCalm(ctx context.Context, cfg config.Config) error {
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
			return fmt.Errorf("Commit RAM terlalu penuh (%.1f%% >= %.0f%%). Perbesar Pagefile atau klik Trim RAM dulu", mem.CommitLoadPct, maxRAM)
		}
		if cpu <= maxCPU || time.Now().After(deadline) {
			return nil
		}
		b.setPhase(fmt.Sprintf("Menunggu CPU tenang (%.0f%% -> target <= %.0f%%)...", cpu, maxCPU), "")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (b *Bridge) waitForNewPID(ctx context.Context, before map[uint32]bool, timeout time.Duration) uint32 {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return 0
		}
		for _, c := range b.engine.ListClients() {
			if !before[c.PID] {
				return c.PID
			}
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(1 * time.Second):
		}
	}
	return 0
}

func (b *Bridge) callRAMLaunch(account, placeID, jobID, password string) error {
	q := url.Values{}
	q.Set("Account", account)
	q.Set("PlaceId", strings.TrimSpace(placeID))
	if strings.TrimSpace(jobID) != "" {
		q.Set("JobId", strings.TrimSpace(jobID))
	}
	if password != "" {
		q.Set("Password", password)
	}
	endpoint := b.baseURL() + "/LaunchAccount?" + q.Encode()
	resp, err := b.client.Get(endpoint)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
