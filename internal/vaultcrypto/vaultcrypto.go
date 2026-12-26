package vaultcrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

const (
	CurrentVersion = 2
	DefaultKDF     = "pbkdf2-sha256"
	DefaultIter    = 310000
	SaltSize       = 16
	KeySize        = 32 // AES-256
	NonceSize      = 12 // GCM standard nonce
)

var (
	ErrInvalidPasscode = errors.New("kode enkripsi salah atau file brankas rusak")
	ErrWeakPasscode    = errors.New("kode enkripsi minimal 4 karakter")
)

// Envelope is the on-disk authenticated encrypted container (vault.enc.json).
type Envelope struct {
	Version       int    `json:"version"`
	KDF           string `json:"kdf"`
	Iterations    int    `json:"iterations"`
	SaltB64       string `json:"saltB64"`
	NonceB64      string `json:"nonceB64"`
	CiphertextB64 string `json:"ciphertextB64"`
}

// DerivedSession holds the in-memory AES-256 key and KDF metadata while unlocked.
type DerivedSession struct {
	Key        []byte
	Salt       []byte
	Iterations int
}

// Wipe zeroes sensitive key material in RAM.
func (s *DerivedSession) Wipe() {
	if s == nil {
		return
	}
	clear(s.Key)
	s.Key = nil
}

// NewSession derives a fresh 256-bit key with a new random 16-byte salt.
func NewSession(passcode string) (*DerivedSession, error) {
	if len(passcode) < 4 {
		return nil, ErrWeakPasscode
	}
	salt := make([]byte, SaltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("gagal membuat salt acak: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, passcode, salt, DefaultIter, KeySize)
	if err != nil {
		return nil, fmt.Errorf("pbkdf2 gagal: %w", err)
	}
	return &DerivedSession{
		Key:        key,
		Salt:       salt,
		Iterations: DefaultIter,
	}, nil
}

// DeriveFromEnvelope derives a key from passcode using the envelope's salt and iteration count.
func DeriveFromEnvelope(passcode string, env Envelope) (*DerivedSession, error) {
	if env.Version != CurrentVersion || env.KDF != DefaultKDF {
		return nil, fmt.Errorf("format brankas tidak didukung (v%d / %s)", env.Version, env.KDF)
	}
	if env.Iterations < 10000 {
		return nil, fmt.Errorf("jumlah iterasi KDF tidak valid")
	}
	salt, err := base64.StdEncoding.DecodeString(env.SaltB64)
	if err != nil || len(salt) < SaltSize {
		return nil, fmt.Errorf("salt brankas tidak valid")
	}
	key, err := pbkdf2.Key(sha256.New, passcode, salt, env.Iterations, KeySize)
	if err != nil {
		return nil, fmt.Errorf("pbkdf2 gagal: %w", err)
	}
	return &DerivedSession{
		Key:        key,
		Salt:       salt,
		Iterations: env.Iterations,
	}, nil
}

// Seal encrypts plaintext bytes using AES-256-GCM with a fresh random 12-byte nonce.
func (s *DerivedSession) Seal(plaintext []byte) (Envelope, error) {
	if s == nil || len(s.Key) != KeySize {
		return Envelope{}, errors.New("sesi enkripsi terkunci")
	}
	block, err := aes.NewCipher(s.Key)
	if err != nil {
		return Envelope{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return Envelope{}, err
	}
	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return Envelope{}, err
	}
	// Bind version & KDF metadata as Additional Authenticated Data (AAD) to prevent downgrade/tampering
	aad := []byte(fmt.Sprintf("HLMANAGER:v%d:%s:%d", CurrentVersion, DefaultKDF, s.Iterations))
	ct := gcm.Seal(nil, nonce, plaintext, aad)
	return Envelope{
		Version:       CurrentVersion,
		KDF:           DefaultKDF,
		Iterations:    s.Iterations,
		SaltB64:       base64.StdEncoding.EncodeToString(s.Salt),
		NonceB64:      base64.StdEncoding.EncodeToString(nonce),
		CiphertextB64: base64.StdEncoding.EncodeToString(ct),
	}, nil
}

// Open decrypts and authenticates an Envelope using the derived key.
func (s *DerivedSession) Open(env Envelope) ([]byte, error) {
	if s == nil || len(s.Key) != KeySize {
		return nil, errors.New("sesi enkripsi terkunci")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.NonceB64)
	if err != nil || len(nonce) != NonceSize {
		return nil, ErrInvalidPasscode
	}
	ct, err := base64.StdEncoding.DecodeString(env.CiphertextB64)
	if err != nil || len(ct) == 0 {
		return nil, ErrInvalidPasscode
	}
	block, err := aes.NewCipher(s.Key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	aad := []byte(fmt.Sprintf("HLMANAGER:v%d:%s:%d", env.Version, env.KDF, env.Iterations))
	plain, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, ErrInvalidPasscode
	}
	return plain, nil
}

// WriteEnvelopeAtomic writes the encrypted JSON envelope atomically with 0600 permissions.
func WriteEnvelopeAtomic(path string, env Envelope) error {
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadEnvelope parses an encrypted vault file from disk.
func ReadEnvelope(path string) (Envelope, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Envelope{}, err
	}
	var env Envelope
	if err := json.Unmarshal(b, &env); err != nil {
		return Envelope{}, err
	}
	return env, nil
}

// SecureDeleteFile overwrites a legacy file with zeroes before deleting it.
func SecureDeleteFile(path string) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	if info.Size() > 0 && info.Size() < 16*1024*1024 {
		zeros := make([]byte, info.Size())
		_ = os.WriteFile(path, zeros, 0o600)
	}
	_ = os.Remove(path)
}
