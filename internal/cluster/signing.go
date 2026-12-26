package cluster

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	HeaderTimestamp = "X-HLM-Timestamp"
	HeaderNonce     = "X-HLM-Nonce"
	HeaderSignature = "X-HLM-Signature"

	MaxClockSkew  = 90 * time.Second
	CommandMaxAge = 120 * time.Second
	NonceTTL      = 3 * time.Minute
)

// ReplayCache tracks recently seen nonces to block replay attacks within NonceTTL.
type ReplayCache struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func NewReplayCache() *ReplayCache {
	return &ReplayCache{
		seen: make(map[string]time.Time),
	}
}

// CheckAndRecord returns true if nonce is fresh and records it; returns false if replayed.
func (c *ReplayCache) CheckAndRecord(nonce string, now time.Time) bool {
	if nonce == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if exp, exists := c.seen[nonce]; exists && now.Before(exp) {
		return false
	}
	c.seen[nonce] = now.Add(NonceTTL)
	if len(c.seen) > 256 {
		for k, exp := range c.seen {
			if !now.Before(exp) {
				delete(c.seen, k)
			}
		}
	}
	return true
}

func GenerateNonce() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// deriveRelayKey derives a 32-byte AES-256 key from clusterSecret, matching Cloud Hub Node.js byte-for-byte.
func deriveRelayKey(secret string) [32]byte {
	return sha256.Sum256([]byte("hlm-cookie-relay-v1:" + strings.TrimSpace(secret)))
}

// EncryptSecretPayload encrypts sensitive ephemeral relay text using AES-256-GCM (layout: base64(nonce12 || ct || tag16)).
func EncryptSecretPayload(secret, plaintext string) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", fmt.Errorf("cluster secret kosong")
	}
	key := deriveRelayKey(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptSecretPayload decrypts an AES-256-GCM base64(nonce12 || ct || tag16) payload from Cloud Hub / Master Hub.
func DecryptSecretPayload(secret, b64 string) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", fmt.Errorf("cluster secret kosong")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return "", fmt.Errorf("payload terenkripsi tidak valid: %w", err)
	}
	key := deriveRelayKey(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns+gcm.Overhead() {
		return "", fmt.Errorf("payload terenkripsi terlalu pendek")
	}
	plain, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("gagal dekripsi payload (Cluster Secret tidak cocok atau data rusak)")
	}
	return string(plain), nil
}

// SignRequest computes HMAC-SHA256(secret, "<ts>\n<nonce>\n<sha256(body)>").
func SignRequest(secret string, ts int64, nonce string, body []byte) string {
	bodySum := sha256.Sum256(body)
	msg := fmt.Sprintf("%d\n%s\n%s", ts, nonce, hex.EncodeToString(bodySum[:]))
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyRequest validates timestamp freshness, HMAC-SHA256 signature, and nonce uniqueness.
func VerifyRequest(secret, tsHeader, nonce, sigHeader string, body []byte, cache *ReplayCache, now time.Time) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("cluster secret belum dikonfigurasi")
	}
	tsHeader = strings.TrimSpace(tsHeader)
	nonce = strings.TrimSpace(nonce)
	sigHeader = strings.ToLower(strings.TrimSpace(sigHeader))
	if tsHeader == "" || nonce == "" || sigHeader == "" {
		return fmt.Errorf("header HMAC (X-HLM-Timestamp / Nonce / Signature) wajib diisi")
	}
	if len(nonce) < 16 {
		return fmt.Errorf("nonce terlalu pendek")
	}
	ts, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return fmt.Errorf("timestamp tidak valid")
	}
	skew := now.Sub(time.Unix(ts, 0))
	if skew < 0 {
		skew = -skew
	}
	if skew > MaxClockSkew {
		return fmt.Errorf("timestamp di luar batas toleransi (±%ds)", int(MaxClockSkew.Seconds()))
	}
	expected := SignRequest(secret, ts, nonce, body)
	if len(sigHeader) != len(expected) || subtle.ConstantTimeCompare([]byte(sigHeader), []byte(expected)) != 1 {
		return fmt.Errorf("tanda tangan HMAC-SHA256 tidak valid")
	}
	if cache != nil && !cache.CheckAndRecord("req:"+nonce, now) {
		return fmt.Errorf("replay attack terdeteksi: nonce sudah pernah digunakan")
	}
	return nil
}

func commandCanonicalPayload(cmd RemoteCommand) string {
	vaultHash := ""
	if cmd.EncryptedVaultJSON != "" {
		sum := sha256.Sum256([]byte(cmd.EncryptedVaultJSON))
		vaultHash = hex.EncodeToString(sum[:])
	}
	parts := []string{
		cmd.ID,
		cmd.Action,
		strconv.FormatInt(cmd.IssuedAt, 10),
		cmd.Nonce,
		strings.Join(cmd.AccountIDs, ","),
		cmd.PlaceID,
		cmd.JobID,
		cmd.PrivateCode,
		strconv.FormatUint(uint64(cmd.PID), 10),
		vaultHash,
	}
	if cmd.Group != "" || cmd.Note != "" {
		parts = append(parts, cmd.Group, cmd.Note)
	}
	if cmd.EncryptedCookies != "" {
		sum := sha256.Sum256([]byte(cmd.EncryptedCookies))
		verifyFlag := "0"
		if cmd.Verify {
			verifyFlag = "1"
		}
		parts = append(parts, hex.EncodeToString(sum[:]), verifyFlag)
	}
	if cmd.OptimizerJSON != "" {
		sum := sha256.Sum256([]byte(cmd.OptimizerJSON))
		parts = append(parts, hex.EncodeToString(sum[:]))
	}
	if cmd.AutoLaunch || cmd.LaunchDelaySec > 0 {
		alFlag := "0"
		if cmd.AutoLaunch {
			alFlag = "1"
		}
		parts = append(parts, alFlag, strconv.Itoa(cmd.LaunchDelaySec))
	}
	return strings.Join(parts, "|")
}

// SignCommand attaches Nonce, IssuedAt, and HMAC-SHA256 Signature to a RemoteCommand.
func SignCommand(secret string, cmd *RemoteCommand) {
	if cmd.Nonce == "" {
		cmd.Nonce = GenerateNonce()
	}
	if cmd.IssuedAt == 0 {
		cmd.IssuedAt = time.Now().Unix()
	}
	mac := hmac.New(sha256.New, []byte(strings.TrimSpace(secret)))
	_, _ = mac.Write([]byte(commandCanonicalPayload(*cmd)))
	cmd.Signature = hex.EncodeToString(mac.Sum(nil))
}

// VerifyCommand checks HMAC-SHA256 signature, IssuedAt freshness, and replay cache on a RemoteCommand.
func VerifyCommand(secret string, cmd RemoteCommand, cache *ReplayCache, now time.Time) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("cluster secret kosong")
	}
	if cmd.Signature == "" || cmd.Nonce == "" || cmd.IssuedAt == 0 {
		return fmt.Errorf("perintah jarak jauh tidak memiliki tanda tangan HMAC")
	}
	age := now.Sub(time.Unix(cmd.IssuedAt, 0))
	if age < -MaxClockSkew || age > CommandMaxAge {
		return fmt.Errorf("perintah jarak jauh kedaluwarsa")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(commandCanonicalPayload(cmd)))
	expected := hex.EncodeToString(mac.Sum(nil))
	got := strings.ToLower(strings.TrimSpace(cmd.Signature))
	if len(got) != len(expected) || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return fmt.Errorf("tanda tangan perintah jarak jauh tidak valid")
	}
	if cache != nil && !cache.CheckAndRecord("cmd:"+cmd.ID+":"+cmd.Nonce, now) {
		return fmt.Errorf("replay perintah jarak jauh terdeteksi (%s)", cmd.ID)
	}
	return nil
}
