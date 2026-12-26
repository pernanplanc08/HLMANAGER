package accounts

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"roscale64/internal/vaultcrypto"
	"roscale64/internal/winapi"
)

// VaultSecurityStatus reports lock/setup/migration/storage state to the UI.
type VaultSecurityStatus struct {
	Initialized       bool   `json:"initialized"`
	Unlocked          bool   `json:"unlocked"`
	NeedsSetup        bool   `json:"needsSetup"`
	NeedsMigration    bool   `json:"needsMigration"`
	LegacyCount       int    `json:"legacyCount"`
	FailedAttempts    int    `json:"failedAttempts"`
	LockedUntilSec    int    `json:"lockedUntilSec"`
	AutoLockMinutes   int    `json:"autoLockMinutes"`
	AutoRejoinEnabled bool   `json:"autoRejoinEnabled"`
	StorageDir        string `json:"storageDir"`
	IsPortable        bool   `json:"isPortable"`
	CipherInfo        string `json:"cipherInfo"`
}

type encryptedVaultPayload struct {
	Accounts   []AccountRecord    `json:"accounts"`
	Groups     []GroupRecord      `json:"groups"`
	Quarantine []QuarantineRecord `json:"quarantine,omitempty"`
}

func (v *Vault) hasEncryptedVault() bool {
	return vaultcrypto.HasValidEnvelope(v.encPath)
}

func (v *Vault) countLegacyAccounts() int {
	b, err := os.ReadFile(v.path)
	if err != nil {
		return 0
	}
	var recs []AccountRecord
	if json.Unmarshal(b, &recs) != nil {
		return 0
	}
	return len(recs)
}

func (v *Vault) IsUnlocked() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cryptoSess != nil
}

func (v *Vault) TouchActivity() {
	v.mu.Lock()
	v.lastActivity = time.Now()
	v.mu.Unlock()
}

// CheckAutoLock locks the vault automatically if idle beyond AutoLockMinutes.
func (v *Vault) CheckAutoLock() {
	mins := v.store.Get().AutoLockMinutes
	if mins <= 0 {
		return
	}
	v.mu.Lock()
	shouldLock := v.cryptoSess != nil && !v.lastActivity.IsZero() && time.Since(v.lastActivity) >= time.Duration(mins)*time.Minute
	v.mu.Unlock()
	if shouldLock {
		v.Lock()
		v.engine.Log("info", "Brankas dikunci otomatis setelah idle %d menit.", mins)
	}
}

func (v *Vault) SecurityStatus() VaultSecurityStatus {
	v.mu.Lock()
	defer v.mu.Unlock()

	hasEnc := v.hasEncryptedVault()
	legacyCnt := 0
	if !hasEnc {
		legacyCnt = v.countLegacyAccounts()
	}
	remSec := 0
	if time.Now().Before(v.backoffUntil) {
		remSec = int(time.Until(v.backoffUntil).Seconds()) + 1
	}
	cfg := v.store.Get()

	return VaultSecurityStatus{
		Initialized:       hasEnc,
		Unlocked:          v.cryptoSess != nil,
		NeedsSetup:        !hasEnc,
		NeedsMigration:    !hasEnc && legacyCnt > 0,
		LegacyCount:       legacyCnt,
		FailedAttempts:    v.failedAttempts,
		LockedUntilSec:    remSec,
		AutoLockMinutes:   cfg.AutoLockMinutes,
		AutoRejoinEnabled: cfg.AutoRejoinEnabled,
		StorageDir:        filepath.Dir(v.encPath),
		IsPortable:        v.isPortable,
		CipherInfo:        "PBKDF2-HMAC-SHA256 (310k) + AES-256-GCM",
	}
}

// SetupPasscode initializes a new AES-256-GCM encrypted vault (migrating v2.4 legacy accounts if present).
func (v *Vault) SetupPasscode(passcode string) (migrated int, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.hasEncryptedVault() {
		return 0, fmt.Errorf("brankas terenkripsi sudah ada — gunakan Unlock atau Ubah Passcode")
	}
	sess, err := vaultcrypto.NewSession(passcode)
	if err != nil {
		return 0, err
	}

	// Migrate legacy v2.4 accounts-vault.json + account-groups.json if they exist
	var migratedRecs []AccountRecord
	var migratedGroups []GroupRecord

	if raw, rerr := os.ReadFile(v.path); rerr == nil {
		var legacyRecs []AccountRecord
		if json.Unmarshal(raw, &legacyRecs) == nil {
			for _, lr := range legacyRecs {
				if lr.CookiePlain == "" && lr.CookieEnc != "" {
					if plain, derr := winapi.DPAPIDecrypt(lr.CookieEnc); derr == nil && len(plain) > 0 {
						lr.CookiePlain = string(plain)
					}
				}
				lr.CookieEnc = "" // No longer needed inside AES-256-GCM vault
				migratedRecs = append(migratedRecs, lr)
			}
		}
	}
	if rawG, gerr := os.ReadFile(v.groupsPath); gerr == nil {
		_ = json.Unmarshal(rawG, &migratedGroups)
	}

	v.cryptoSess = sess
	v.records = migratedRecs
	v.groups = migratedGroups
	v.lastActivity = time.Now()
	v.failedAttempts = 0
	v.backoffUntil = time.Time{}

	if err := v.saveLocked(); err != nil {
		v.cryptoSess.Wipe()
		v.cryptoSess = nil
		v.records = nil
		v.groups = nil
		return 0, err
	}

	// Securely wipe legacy plaintext-metadata / DPAPI files after successful encrypted write
	if len(migratedRecs) > 0 {
		vaultcrypto.SecureDeleteFile(v.path)
	}
	if len(migratedGroups) > 0 {
		vaultcrypto.SecureDeleteFile(v.groupsPath)
	}

	v.engine.Log("info", "Brankas AES-256-GCM berhasil dibuat (%d akun lama dimigrasi aman).", len(migratedRecs))
	if v.tele != nil {
		v.tele.TriggerPresenceNow()
	}
	return len(migratedRecs), nil
}

// Unlock decrypts vault.enc.json using the user's local passcode.
func (v *Vault) Unlock(passcode string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if !v.hasEncryptedVault() {
		return fmt.Errorf("brankas belum dibuat — buat kode enkripsi terlebih dahulu")
	}
	if time.Now().Before(v.backoffUntil) {
		rem := int(time.Until(v.backoffUntil).Seconds()) + 1
		return fmt.Errorf("terlalu banyak percobaan salah — coba lagi dalam %d detik", rem)
	}

	env, err := vaultcrypto.ReadEnvelope(v.encPath)
	if err != nil {
		return fmt.Errorf("gagal membaca file brankas: %v", err)
	}
	sess, err := vaultcrypto.DeriveFromEnvelope(passcode, env)
	if err != nil {
		return err
	}
	plain, err := sess.Open(env)
	if err != nil {
		sess.Wipe()
		v.failedAttempts++
		if v.failedAttempts >= 5 {
			backoff := 5 * time.Second
			if v.failedAttempts >= 8 {
				backoff = 15 * time.Second
			}
			if v.failedAttempts >= 10 {
				backoff = 30 * time.Second
			}
			v.backoffUntil = time.Now().Add(backoff)
		}
		return vaultcrypto.ErrInvalidPasscode
	}

	var payload encryptedVaultPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		sess.Wipe()
		return fmt.Errorf("isi brankas korup: %v", err)
	}
	clear(plain)

	if v.cryptoSess != nil {
		v.cryptoSess.Wipe()
	}
	v.cryptoSess = sess
	v.records = payload.Accounts
	v.groups = payload.Groups
	v.quarantine = payload.Quarantine
	v.failedAttempts = 0
	v.backoffUntil = time.Time{}
	v.lastActivity = time.Now()
	v.engine.Log("info", "Brankas berhasil dibuka (%d akun, %d grup, %d karantina).", len(v.records), len(v.groups), len(v.quarantine))
	if v.tele != nil {
		v.tele.TriggerPresenceNow()
	}
	return nil
}

// Lock wipes the in-memory AES key and drops decrypted accounts from RAM.
func (v *Vault) Lock() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cryptoSess != nil {
		v.cryptoSess.Wipe()
		v.cryptoSess = nil
	}
	v.records = nil
	v.groups = nil
	v.quarantine = nil
}

// BackupSnapshot describes one rolling encrypted backup file inside backups/.
type BackupSnapshot struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	CreatedAt string `json:"createdAt"`
}

func (v *Vault) backupDirLocked() string {
	appDir := filepath.Dir(v.encPath)
	if v.isPortable && strings.EqualFold(filepath.Base(appDir), "data") {
		return filepath.Join(filepath.Dir(appDir), "backups")
	}
	return filepath.Join(appDir, "backups")
}

// BackupDir returns the rolling backups directory (.\backups\ in portable mode, or <appDir>\backups).
func (v *Vault) BackupDir() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.backupDirLocked()
}

// CreateRollingBackup copies the current encrypted vault.enc.json into backups/ and prunes to keep latest 10.
func (v *Vault) CreateRollingBackup(reason string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.createRollingBackupLocked(reason)
}

func (v *Vault) createRollingBackupLocked(reason string) (string, error) {
	raw, err := os.ReadFile(v.encPath)
	if err != nil {
		return "", fmt.Errorf("file brankas belum ada: %w", err)
	}
	bDir := v.backupDirLocked()
	if err := os.MkdirAll(bDir, 0o755); err != nil {
		return "", err
	}
	cleanReason := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.TrimSpace(reason))
	if cleanReason == "" {
		cleanReason = "auto"
	}
	fname := fmt.Sprintf("vault-%s-%s.enc.json", time.Now().Format("20060102-150405"), cleanReason)
	full := filepath.Join(bDir, fname)
	if err := os.WriteFile(full, raw, 0o600); err != nil {
		return "", err
	}

	// Prune older snapshots keeping latest 10
	entries, err := os.ReadDir(bDir)
	if err == nil {
		type fItem struct {
			name string
			mod  time.Time
		}
		var snaps []fItem
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".enc.json") {
				continue
			}
			if info, ierr := e.Info(); ierr == nil {
				snaps = append(snaps, fItem{name: e.Name(), mod: info.ModTime()})
			}
		}
		sort.Slice(snaps, func(i, j int) bool { return snaps[i].mod.After(snaps[j].mod) })
		for i := 10; i < len(snaps); i++ {
			_ = os.Remove(filepath.Join(bDir, snaps[i].name))
		}
	}
	return fname, nil
}

// ListRollingBackups lists encrypted rolling backup snapshots newest-first.
func (v *Vault) ListRollingBackups() []BackupSnapshot {
	bDir := v.BackupDir()
	entries, err := os.ReadDir(bDir)
	if err != nil {
		return []BackupSnapshot{}
	}
	type snapSort struct {
		snap BackupSnapshot
		mod  time.Time
	}
	var list []snapSort
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".enc.json") {
			continue
		}
		if info, ierr := e.Info(); ierr == nil {
			list = append(list, snapSort{
				snap: BackupSnapshot{
					Name:      e.Name(),
					SizeBytes: info.Size(),
					CreatedAt: info.ModTime().Format("2006-01-02 15:04:05"),
				},
				mod: info.ModTime(),
			})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	out := make([]BackupSnapshot, 0, len(list))
	for _, item := range list {
		out = append(out, item.snap)
	}
	return out
}

// RestoreRollingBackup restores a named snapshot from backups/ safely (rejects path traversal).
func (v *Vault) RestoreRollingBackup(name string) error {
	clean := filepath.Base(strings.TrimSpace(name))
	if clean == "" || clean != name || !strings.HasSuffix(clean, ".enc.json") {
		return fmt.Errorf("nama file snapshot tidak valid")
	}
	raw, err := os.ReadFile(filepath.Join(v.BackupDir(), clean))
	if err != nil {
		return fmt.Errorf("gagal membaca snapshot %s: %v", clean, err)
	}
	return v.RestoreEncryptedBackup(raw)
}

// ReadEncryptedBackup returns the raw encrypted vault.enc.json bytes for safe offline backup.
func (v *Vault) ReadEncryptedBackup() ([]byte, error) {
	v.mu.Lock()
	encPath := v.encPath
	v.mu.Unlock()
	raw, err := os.ReadFile(encPath)
	if err != nil {
		return nil, fmt.Errorf("file brankas belum ada: %w", err)
	}
	return raw, nil
}

// RestoreEncryptedBackup validates an encrypted vault envelope, atomically replaces vault.enc.json,
// and locks the vault so the user immediately unlocks it with that backup's passcode.
func (v *Vault) RestoreEncryptedBackup(raw []byte) error {
	var env vaultcrypto.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("file backup bukan JSON valid: %v", err)
	}
	if env.Version != vaultcrypto.CurrentVersion || env.KDF != vaultcrypto.DefaultKDF {
		return fmt.Errorf("format backup tidak didukung (v%d / %s)", env.Version, env.KDF)
	}
	if env.Iterations < 10000 {
		return fmt.Errorf("iterasi KDF backup tidak valid")
	}
	salt, err := base64.StdEncoding.DecodeString(env.SaltB64)
	if err != nil || len(salt) < vaultcrypto.SaltSize {
		return fmt.Errorf("salt backup tidak valid")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.NonceB64)
	if err != nil || len(nonce) != vaultcrypto.NonceSize {
		return fmt.Errorf("nonce backup tidak valid")
	}
	ct, err := base64.StdEncoding.DecodeString(env.CiphertextB64)
	if err != nil || len(ct) < 16 {
		return fmt.Errorf("ciphertext backup tidak valid")
	}

	_, _ = v.CreateRollingBackup("before-restore")

	v.mu.Lock()
	encPath := v.encPath
	v.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(encPath), 0o755); err != nil {
		return err
	}
	if err := vaultcrypto.WriteEnvelopeAtomic(encPath, env); err != nil {
		return err
	}
	v.Lock()
	v.engine.Log("info", "Backup brankas terenkripsi berhasil di-restore. Masukkan kode enkripsi backup untuk membuka.")
	return nil
}

// MigrateToPortable copies vault, config, and bindings to <exeDir>/data and writes <exeDir>/portable.mode.
func (v *Vault) MigrateToPortable(exeDir string) (string, error) {
	if strings.TrimSpace(exeDir) == "" {
		return "", fmt.Errorf("folder executable tidak valid")
	}
	targetDir := filepath.Join(exeDir, "data")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", fmt.Errorf("gagal membuat folder portable %s: %v", targetDir, err)
	}

	v.mu.Lock()
	srcDir := filepath.Dir(v.encPath)
	v.mu.Unlock()

	if filepath.Clean(srcDir) != filepath.Clean(targetDir) {
		files := []string{"vault.enc.json", "roscale64-config.json", "runtime-bindings.json"}
		for _, name := range files {
			src := filepath.Join(srcDir, name)
			data, err := os.ReadFile(src)
			if err != nil {
				continue
			}
			dst := filepath.Join(targetDir, name)
			perm := os.FileMode(0o644)
			if name == "vault.enc.json" {
				perm = 0o600
			}
			if err := os.WriteFile(dst, data, perm); err != nil {
				return "", fmt.Errorf("gagal menyalin %s ke portable: %v", name, err)
			}
		}
	}

	markerPath := filepath.Join(exeDir, "portable.mode")
	markerNote := "HLMANAGER Portable Mode active — data stored in .\\data\\\n"
	if err := os.WriteFile(markerPath, []byte(markerNote), 0o644); err != nil {
		return "", fmt.Errorf("gagal membuat penanda portable.mode: %v", err)
	}

	v.engine.Log("info", "Migrasi ke Mode Portable selesai (%s). Restart aplikasi untuk memakai folder baru secara penuh.", targetDir)
	return targetDir, nil
}

// VerifyPasscode validates the passcode against vault.enc.json without changing state (used for Export & ChangePasscode).
func (v *Vault) VerifyPasscode(passcode string) error {
	env, err := vaultcrypto.ReadEnvelope(v.encPath)
	if err != nil {
		return fmt.Errorf("file brankas tidak ditemukan")
	}
	sess, err := vaultcrypto.DeriveFromEnvelope(passcode, env)
	if err != nil {
		return err
	}
	defer sess.Wipe()
	plain, err := sess.Open(env)
	if err != nil {
		return vaultcrypto.ErrInvalidPasscode
	}
	clear(plain)
	return nil
}

// ChangePasscode verifies the old passcode, derives a fresh salt + AES-256 key, and re-encrypts the vault atomically.
func (v *Vault) ChangePasscode(oldPasscode, newPasscode string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.cryptoSess == nil {
		return fmt.Errorf("buka kunci brankas terlebih dahulu")
	}
	if len(newPasscode) < 4 {
		return vaultcrypto.ErrWeakPasscode
	}
	env, err := vaultcrypto.ReadEnvelope(v.encPath)
	if err != nil {
		return err
	}
	checkSess, err := vaultcrypto.DeriveFromEnvelope(oldPasscode, env)
	if err != nil {
		return err
	}
	plain, err := checkSess.Open(env)
	checkSess.Wipe()
	if err != nil {
		return fmt.Errorf("kode enkripsi lama salah")
	}
	clear(plain)

	// Create automatic rolling backup before re-encrypting vault with new passcode
	_, _ = v.createRollingBackupLocked("before-passcode-change")

	newSess, err := vaultcrypto.NewSession(newPasscode)
	if err != nil {
		return err
	}
	oldSess := v.cryptoSess
	v.cryptoSess = newSess
	if err := v.saveLocked(); err != nil {
		v.cryptoSess = oldSess
		newSess.Wipe()
		return err
	}
	oldSess.Wipe()
	v.lastActivity = time.Now()
	v.engine.Log("info", "Kode enkripsi lokal berhasil diperbarui & brankas dienkripsi ulang dengan salt baru.")
	return nil
}

// saveEncryptedLocked seals both Accounts and Groups into vault.enc.json using AES-256-GCM.
func (v *Vault) saveEncryptedLocked() error {
	if v.cryptoSess == nil {
		return fmt.Errorf("brankas terkunci")
	}
	if err := os.MkdirAll(filepath.Dir(v.encPath), 0o755); err != nil {
		return err
	}
	payload := encryptedVaultPayload{
		Accounts:   v.records,
		Groups:     v.groups,
		Quarantine: v.quarantine,
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	defer clear(plain)

	env, err := v.cryptoSess.Seal(plain)
	if err != nil {
		return err
	}
	if err := vaultcrypto.WriteEnvelopeAtomic(v.encPath, env); err != nil {
		if v.engine != nil {
			v.engine.Log("error", "KRITIS: Gagal menyimpan brankas ke %s: %v", v.encPath, err)
		}
		return err
	}
	return nil
}

// BulkSearchResult holds matches and missing usernames for Bulk Username Search.
type BulkSearchResult struct {
	Mode             string   `json:"mode"`
	TotalQueries     int      `json:"totalQueries"`
	MatchedCount     int      `json:"matchedCount"`
	NotFoundCount    int      `json:"notFoundCount"`
	MatchedIDs       []string `json:"matchedIds"`
	MatchedUsernames []string `json:"matchedUsernames"`
	NotFound         []string `json:"notFound"`
}

// BulkSearchUsernames parses multi-line/comma/space username lists and finds exact or partial matches in the vault.
func (v *Vault) BulkSearchUsernames(rawText string, mode string) BulkSearchResult {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "contains" {
		mode = "exact"
	}

	// Split by newline, comma, semicolon, tab, or space
	tokens := strings.FieldsFunc(rawText, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';' || r == '\t' || r == ' '
	})

	seenQuery := make(map[string]bool)
	var queries []string
	for _, tok := range tokens {
		tok = strings.TrimSpace(strings.Trim(tok, `"'`))
		if tok == "" {
			continue
		}
		// Support username:password or username:note paste format
		if colon := strings.Index(tok, ":"); colon > 0 {
			tok = strings.TrimSpace(tok[:colon])
		}
		if tok == "" {
			continue
		}
		low := strings.ToLower(tok)
		if !seenQuery[low] {
			seenQuery[low] = true
			queries = append(queries, tok)
		}
	}

	v.mu.Lock()
	recs := append([]AccountRecord(nil), v.records...)
	v.mu.Unlock()

	res := BulkSearchResult{
		Mode:             mode,
		TotalQueries:     len(queries),
		MatchedIDs:       []string{},
		MatchedUsernames: []string{},
		NotFound:         []string{},
	}

	matchedIDSet := make(map[string]bool)
	for _, q := range queries {
		qLow := strings.ToLower(q)
		foundAny := false
		for _, r := range recs {
			uLow := strings.ToLower(r.Username)
			dLow := strings.ToLower(r.DisplayName)
			uidStr := ""
			if r.UserID > 0 {
				uidStr = strconv.FormatInt(r.UserID, 10)
			}

			hit := false
			if mode == "contains" {
				hit = strings.Contains(uLow, qLow) || (dLow != "" && strings.Contains(dLow, qLow)) || (uidStr != "" && strings.Contains(uidStr, qLow))
			} else {
				hit = uLow == qLow || (dLow != "" && dLow == qLow) || (uidStr != "" && uidStr == qLow)
			}
			if hit {
				foundAny = true
				if !matchedIDSet[r.ID] {
					matchedIDSet[r.ID] = true
					res.MatchedIDs = append(res.MatchedIDs, r.ID)
					res.MatchedUsernames = append(res.MatchedUsernames, r.Username)
				}
			}
		}
		if !foundAny {
			res.NotFound = append(res.NotFound, q)
		}
	}

	res.MatchedCount = len(res.MatchedIDs)
	res.NotFoundCount = len(res.NotFound)
	return res
}
