package optimizer

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"roscale64/internal/winapi"
)

const (
	directXGpuPrefKey  = `Software\Microsoft\DirectX\UserGpuPreferences`
	memoryMgmtKey      = `SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management`
)

type GraphicsStatus struct {
	RobloxFound          bool     `json:"robloxFound"`
	RobloxVersions       []string `json:"robloxVersions"`
	GlobalSettingsPath   string   `json:"globalSettingsPath"`
	HasGlobalBackup      bool     `json:"hasGlobalBackup"`
	SmoothPlasticActive  bool     `json:"smoothPlasticActive"`
	TextureBackupPath    string   `json:"textureBackupPath"`
	CurrentFpsCap        int      `json:"currentFpsCap"`
	CurrentQualityLevel  int      `json:"currentQualityLevel"`
	PagefileConfig       []string `json:"pagefileConfig"`
	HasPagefileBackup    bool     `json:"hasPagefileBackup"`
}

func localAppData() string {
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		return v
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "AppData", "Local")
}

// FindRobloxVersionDirs returns version directories containing RobloxPlayerBeta.exe
// across official Roblox, Bloxstrap, Fishstrap, and Program Files installations.
func FindRobloxVersionDirs() []string {
	var found []string
	seen := map[string]bool{}
	roots := []string{
		filepath.Join(localAppData(), "Roblox", "Versions"),
		filepath.Join(localAppData(), "Bloxstrap", "Versions"),
		filepath.Join(localAppData(), "Fishstrap", "Versions"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Roblox", "Versions"),
		filepath.Join(os.Getenv("ProgramFiles"), "Roblox", "Versions"),
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			dir := filepath.Join(root, ent.Name())
			exe := filepath.Join(dir, "RobloxPlayerBeta.exe")
			if _, err := os.Stat(exe); err == nil && !seen[dir] {
				seen[dir] = true
				found = append(found, dir)
			}
		}
	}
	sort.Strings(found)
	return found
}

// FindNewestRobloxExecutable locates the best Roblox executable for direct fallback launch
// when the Windows roblox-player: URI protocol is missing/broken (ShellExecute code 31).
// Returns (exePath, kind) where kind is "player" (RobloxPlayerBeta.exe) or "launcher" (Bloxstrap/Fishstrap/RobloxPlayerLauncher.exe).
func FindNewestRobloxExecutable(customPath string) (string, string) {
	classify := func(p string) string {
		base := strings.ToLower(filepath.Base(p))
		if base == "bloxstrap.exe" || base == "fishstrap.exe" || base == "robloxplayerlauncher.exe" {
			return "launcher"
		}
		return "player"
	}

	if cp := strings.TrimSpace(customPath); cp != "" {
		if info, err := os.Stat(cp); err == nil {
			if !info.IsDir() {
				return cp, classify(cp)
			}
			candidate := filepath.Join(cp, "RobloxPlayerBeta.exe")
			if _, err := os.Stat(candidate); err == nil {
				return candidate, "player"
			}
		}
	}

	// Prefer the most recently modified RobloxPlayerBeta.exe across all known version folders
	var newestPath string
	var newestMod int64
	for _, dir := range FindRobloxVersionDirs() {
		exe := filepath.Join(dir, "RobloxPlayerBeta.exe")
		if info, err := os.Stat(exe); err == nil && !info.IsDir() {
			mt := info.ModTime().UnixNano()
			if newestPath == "" || mt > newestMod {
				newestPath = exe
				newestMod = mt
			}
		}
	}
	if newestPath != "" {
		return newestPath, "player"
	}

	// Fallback to Bloxstrap / Fishstrap / RobloxPlayerLauncher bootstrappers if present
	bootstrappers := []string{
		filepath.Join(localAppData(), "Bloxstrap", "Bloxstrap.exe"),
		filepath.Join(localAppData(), "Fishstrap", "Fishstrap.exe"),
		filepath.Join(localAppData(), "Roblox", "Versions", "RobloxPlayerLauncher.exe"),
	}
	for _, b := range bootstrappers {
		if info, err := os.Stat(b); err == nil && !info.IsDir() {
			return b, "launcher"
		}
	}
	return "", ""
}

func GlobalBasicSettingsPath() string {
	return filepath.Join(localAppData(), "Roblox", "GlobalBasicSettings_13.xml")
}

func (e *Engine) GetGraphicsStatus(appDir string) GraphicsStatus {
	versions := FindRobloxVersionDirs()
	gPath := GlobalBasicSettingsPath()
	backupXML := filepath.Join(appDir, "GlobalBasicSettings_13.backup.xml")
	texBackup := filepath.Join(appDir, "texture-backup")
	pfBackup := filepath.Join(appDir, "pagefile-backup.json")

	st := GraphicsStatus{
		RobloxFound:        len(versions) > 0,
		RobloxVersions:     versions,
		GlobalSettingsPath: gPath,
		TextureBackupPath:  texBackup,
	}
	if _, err := os.Stat(backupXML); err == nil {
		st.HasGlobalBackup = true
	}
	if entries, err := os.ReadDir(texBackup); err == nil && len(entries) > 0 {
		st.SmoothPlasticActive = true
	}
	if _, err := os.Stat(pfBackup); err == nil {
		st.HasPagefileBackup = true
	}
	if data, err := os.ReadFile(gPath); err == nil {
		s := string(data)
		st.CurrentFpsCap = extractXMLInt(s, "FramerateCap")
		st.CurrentQualityLevel = extractXMLInt(s, "SavedQualityLevel")
	}
	if pf, err := winapi.RegReadHKLMStringList(memoryMgmtKey, "PagingFiles"); err == nil {
		st.PagefileConfig = pf
	}
	return st
}

func extractXMLInt(xmlText, attrName string) int {
	re := regexp.MustCompile(`name="` + regexp.QuoteMeta(attrName) + `">([^<]+)</`)
	m := re.FindStringSubmatch(xmlText)
	if len(m) < 2 {
		return 0
	}
	v, _ := strconv.Atoi(strings.TrimSpace(m[1]))
	return v
}

func replaceXMLTagValue(xmlText, attrName, newValue string) string {
	re := regexp.MustCompile(`(name="` + regexp.QuoteMeta(attrName) + `">)([^<]*)(</)`)
	return re.ReplaceAllString(xmlText, "${1}"+newValue+"${3}")
}

// ApplyGlobalGraphicsSettings backs up and updates GlobalBasicSettings_13.xml for ultra-light rendering.
func (e *Engine) ApplyGlobalGraphicsSettings(appDir string, fpsCap int, qualityLevel int, muteVolume bool, graphicsAPI string) error {
	gPath := GlobalBasicSettingsPath()
	raw, err := os.ReadFile(gPath)
	if err != nil {
		return fmt.Errorf("GlobalBasicSettings_13.xml tidak ditemukan (%s). Jalankan Roblox minimal 1x terlebih dahulu", gPath)
	}
	backupPath := filepath.Join(appDir, "GlobalBasicSettings_13.backup.xml")
	if _, err := os.Stat(backupPath); os.IsNotExist(err) {
		_ = os.MkdirAll(appDir, 0o755)
		_ = os.WriteFile(backupPath, raw, 0o644)
	}

	if fpsCap < 5 {
		fpsCap = 5
	}
	if fpsCap > 240 {
		fpsCap = 240
	}
	if qualityLevel < 1 {
		qualityLevel = 1
	}
	if qualityLevel > 10 {
		qualityLevel = 10
	}

	content := string(raw)
	content = replaceXMLTagValue(content, "SavedQualityLevel", strconv.Itoa(qualityLevel))
	content = replaceXMLTagValue(content, "GraphicsQualityLevel", strconv.Itoa(qualityLevel))
	content = replaceXMLTagValue(content, "FramerateCap", strconv.Itoa(fpsCap))
	if muteVolume {
		content = replaceXMLTagValue(content, "MasterVolume", "0")
	}
	// GraphicsMode: 1=Auto, 2=D3D11, 3=D3D9, 4=OpenGL, 6=Vulkan
	switch strings.ToLower(graphicsAPI) {
	case "d3d11":
		content = replaceXMLTagValue(content, "GraphicsMode", "2")
	case "vulkan":
		content = replaceXMLTagValue(content, "GraphicsMode", "6")
	case "auto":
		content = replaceXMLTagValue(content, "GraphicsMode", "1")
	}

	if err := os.WriteFile(gPath, []byte(content), 0o644); err != nil {
		return err
	}
	e.Log("info", "GlobalBasicSettings_13.xml diperbarui: FPS Cap=%d, Quality=%d, API=%s (berlaku untuk client yang baru dibuka).", fpsCap, qualityLevel, graphicsAPI)
	return nil
}

func (e *Engine) RestoreGlobalGraphicsSettings(appDir string) error {
	backupPath := filepath.Join(appDir, "GlobalBasicSettings_13.backup.xml")
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		return fmt.Errorf("backup GlobalBasicSettings_13.backup.xml belum ada")
	}
	if err := os.WriteFile(GlobalBasicSettingsPath(), raw, 0o644); err != nil {
		return err
	}
	e.Log("info", "GlobalBasicSettings_13.xml berhasil dikembalikan dari backup asli.")
	return nil
}

// ToggleSmoothPlastic moves heavy material textures out of Roblox's PlatformContent/pc/textures
// into a safe backup directory (or restores them 1-click).
func (e *Engine) ToggleSmoothPlastic(appDir string, enable bool) (int, error) {
	versions := FindRobloxVersionDirs()
	if len(versions) == 0 {
		return 0, fmt.Errorf("folder instalasi RobloxPlayerBeta.exe tidak ditemukan")
	}
	backupRoot := filepath.Join(appDir, "texture-backup")
	moved := 0

	if enable {
		for _, vDir := range versions {
			texDir := filepath.Join(vDir, "PlatformContent", "pc", "textures")
			entries, err := os.ReadDir(texDir)
			if err != nil {
				continue
			}
			verName := filepath.Base(vDir)
			destBase := filepath.Join(backupRoot, verName)
			_ = os.MkdirAll(destBase, 0o755)

			for _, ent := range entries {
				name := strings.ToLower(ent.Name())
				// Keep sky & water textures intact so UI/skybox don't glitch
				if name == "sky" || name == "water" {
					continue
				}
				src := filepath.Join(texDir, ent.Name())
				dst := filepath.Join(destBase, ent.Name())
				if err := movePath(src, dst); err == nil {
					moved++
				}
			}
		}
		if moved == 0 {
			return 0, fmt.Errorf("tidak ada tekstur yang dipindahkan (kemungkinan Smooth Plastic sudah aktif)")
		}
		e.Log("info", "Mode Smooth Plastic aktif: %d item tekstur HD dipindahkan ke backup (%s).", moved, backupRoot)
		return moved, nil
	}

	// Restore
	verBackups, err := os.ReadDir(backupRoot)
	if err != nil || len(verBackups) == 0 {
		return 0, fmt.Errorf("tidak ada backup tekstur untuk dipulihkan")
	}
	verMap := map[string]string{}
	for _, vDir := range versions {
		verMap[filepath.Base(vDir)] = vDir
	}
	for _, vb := range verBackups {
		if !vb.IsDir() {
			continue
		}
		targetVDir, ok := verMap[vb.Name()]
		if !ok && len(versions) > 0 {
			targetVDir = versions[len(versions)-1]
		}
		if targetVDir == "" {
			continue
		}
		srcBase := filepath.Join(backupRoot, vb.Name())
		texDir := filepath.Join(targetVDir, "PlatformContent", "pc", "textures")
		_ = os.MkdirAll(texDir, 0o755)
		items, _ := os.ReadDir(srcBase)
		for _, item := range items {
			src := filepath.Join(srcBase, item.Name())
			dst := filepath.Join(texDir, item.Name())
			if err := movePath(src, dst); err == nil {
				moved++
			}
		}
		_ = os.RemoveAll(srcBase)
	}
	e.Log("info", "Tekstur Roblox asli dipulihkan (%d item).", moved)
	return moved, nil
}

func movePath(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// Fallback cross-volume copy + remove
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := copyDir(src, dst); err != nil {
			return err
		}
		return os.RemoveAll(src)
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(p, target)
	})
}

// SetDualGPUPreference configures Windows DirectX UserGpuPreferences for RobloxPlayerBeta.exe.
// mode: "igpu" (Power Saving / GpuPreference=1;), "dgpu" (High Performance / GpuPreference=2;), "auto" (delete override).
func (e *Engine) SetDualGPUPreference(mode string) (int, error) {
	paths := map[string]bool{}
	for _, vDir := range FindRobloxVersionDirs() {
		paths[filepath.Join(vDir, "RobloxPlayerBeta.exe")] = true
	}
	for _, c := range e.ListClients() {
		if c.FullPath != "" {
			paths[c.FullPath] = true
		}
	}
	if len(paths) == 0 {
		return 0, fmt.Errorf("RobloxPlayerBeta.exe tidak ditemukan di sistem")
	}

	updated := 0
	for exePath := range paths {
		var err error
		switch strings.ToLower(mode) {
		case "igpu":
			err = winapi.RegSetHKCUSZ(directXGpuPrefKey, exePath, "GpuPreference=1;")
		case "dgpu":
			err = winapi.RegSetHKCUSZ(directXGpuPrefKey, exePath, "GpuPreference=2;")
		case "auto":
			err = winapi.RegDeleteHKCUValue(directXGpuPrefKey, exePath)
		default:
			return 0, fmt.Errorf("mode GPU tidak valid: %s (pilih igpu, dgpu, atau auto)", mode)
		}
		if err != nil {
			return updated, err
		}
		updated++
	}
	e.Log("info", "Preferensi DirectX GPU (%s) diterapkan ke %d path RobloxPlayerBeta.exe.", strings.ToUpper(mode), updated)
	return updated, nil
}

// SweepRobloxCache cleans temporary Roblox HTTP cache & old logs safely.
func (e *Engine) SweepRobloxCache() (freedMB float64, filesDeleted int) {
	dirs := []string{
		filepath.Join(os.TempDir(), "Roblox"),
		filepath.Join(localAppData(), "Roblox", "logs"),
	}
	var freedBytes int64
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			full := filepath.Join(d, ent.Name())
			info, err := ent.Info()
			if err != nil {
				continue
			}
			if ent.IsDir() {
				var dirSize int64
				_ = filepath.Walk(full, func(_ string, fi os.FileInfo, er error) error {
					if er == nil && !fi.IsDir() {
						dirSize += fi.Size()
					}
					return nil
				})
				if err := os.RemoveAll(full); err == nil {
					freedBytes += dirSize
					filesDeleted++
				}
			} else {
				if err := os.Remove(full); err == nil {
					freedBytes += info.Size()
					filesDeleted++
				}
			}
		}
	}
	freedMB = float64(freedBytes) / (1024 * 1024)
	e.Log("info", "Cache Roblox dibersihkan: %d item dihapus (~%.1f MB lega).", filesDeleted, freedMB)
	return freedMB, filesDeleted
}

type pagefileBackup struct {
	Original []string `json:"original"`
}

// SetPagefileSizeGB configures Windows Virtual Memory (PagingFiles) safely with backup. Requires Admin + Reboot.
func (e *Engine) SetPagefileSizeGB(appDir string, drive string, sizeGB int) error {
	if !winapi.IsAdmin() {
		return fmt.Errorf("ubah Pagefile membutuhkan hak Administrator (klik 'Restart Admin')")
	}
	if sizeGB < 4 || sizeGB > 128 {
		return fmt.Errorf("ukuran Pagefile harus antara 4 GB sampai 128 GB")
	}
	drive = strings.TrimSpace(strings.ToUpper(drive))
	if len(drive) == 0 {
		drive = "C"
	}
	driveLetter := drive[:1]
	if driveLetter[0] < 'A' || driveLetter[0] > 'Z' {
		return fmt.Errorf("huruf drive tidak valid: %s", drive)
	}

	backupPath := filepath.Join(appDir, "pagefile-backup.json")
	if _, err := os.Stat(backupPath); os.IsNotExist(err) {
		orig, _ := winapi.RegReadHKLMStringList(memoryMgmtKey, "PagingFiles")
		if len(orig) == 0 {
			orig = []string{`?:\pagefile.sys`}
		}
		_ = os.MkdirAll(appDir, 0o755)
		b, _ := json.MarshalIndent(pagefileBackup{Original: orig}, "", "  ")
		_ = os.WriteFile(backupPath, b, 0o644)
	}

	sizeMB := sizeGB * 1024
	entry := fmt.Sprintf(`%s:\pagefile.sys %d %d`, driveLetter, sizeMB, sizeMB)
	if err := winapi.RegWriteHKLMMultiSZ(memoryMgmtKey, "PagingFiles", []string{entry}); err != nil {
		return err
	}
	e.Log("info", "Pagefile diatur ke %s:\\pagefile.sys (%d GB). Restart Windows 1x agar aktif penuh.", driveLetter, sizeGB)
	return nil
}

func (e *Engine) RestorePagefile(appDir string) error {
	if !winapi.IsAdmin() {
		return fmt.Errorf("pulihkan Pagefile membutuhkan hak Administrator")
	}
	backupPath := filepath.Join(appDir, "pagefile-backup.json")
	orig := []string{`?:\pagefile.sys`}
	if b, err := os.ReadFile(backupPath); err == nil {
		var pb pagefileBackup
		if json.Unmarshal(b, &pb) == nil && len(pb.Original) > 0 {
			orig = pb.Original
		}
	}
	if err := winapi.RegWriteHKLMMultiSZ(memoryMgmtKey, "PagingFiles", orig); err != nil {
		return err
	}
	e.Log("info", "Pagefile dikembalikan ke pengaturan default Windows. Restart Windows 1x agar aktif penuh.")
	return nil
}
