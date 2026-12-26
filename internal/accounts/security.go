package accounts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"roscale64/internal/vaultcrypto"
	"roscale64/internal/winapi"
)

// VaultSecurityStatus reports lock/setup/migration state to the UI Lock Screen.
type VaultSecurityStatus struct {
	Initialized     bool   `json:"initialized"`
	Unlocked        bool   `json:"unlocked"`
	NeedsSetup      bool   `json:"needsSetup"`
	NeedsMigration  bool   `json:"needsMigration"`
	LegacyCount     int    `json:"legacyCount"`
	FailedAttempts  int    `json:"failedAttempts"`
	LockedUntilSec  int    `json:"lockedUntilSec"`
	AutoLockMinutes int    `json:"autoLockMinutes"`
	CipherInfo      string `json:"cipherInfo"`
}

type encryptedVaultPayload struct {
	Accounts []AccountRecord `json:"accounts"`
	Groups   []GroupRecord   `json:"groups"`
}

func (v *Vault) hasEncryptedVault() bool {
	_, err := os.Stat(v.encPath)
	return err == nil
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

	return VaultSecurityStatus{
		Initialized:     hasEnc,
		Unlocked:        v.cryptoSess != nil,
		NeedsSetup:      !hasEnc,
		NeedsMigration:  !hasEnc && legacyCnt > 0,
		LegacyCount:     legacyCnt,
		FailedAttempts:  v.failedAttempts,
		LockedUntilSec:  remSec,
		AutoLockMinutes: v.store.Get().AutoLockMinutes,
		CipherInfo:      "PBKDF2-HMAC-SHA256 (310k) + AES-256-GCM",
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
	v.failedAttempts = 0
	v.backoffUntil = time.Time{}
	v.lastActivity = time.Now()
	v.engine.Log("info", "Brankas berhasil dibuka (%d akun, %d grup).", len(v.records), len(v.groups))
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
		Accounts: v.records,
		Groups:   v.groups,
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
	return vaultcrypto.WriteEnvelopeAtomic(v.encPath, env)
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
