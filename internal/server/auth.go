package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookieName = "hlm_session"
	sessionTTL        = 24 * time.Hour
	pbkdf2Iterations  = 100000
	maxLoginFailures  = 5
	loginLockoutDur   = 60 * time.Second
)

// pbkdf2SHA256 implements RFC 2898 PBKDF2-HMAC-SHA256 using only Go stdlib.
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := func(key, data []byte) []byte {
		h := hmac.New(sha256.New, key)
		h.Write(data)
		return h.Sum(nil)
	}
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	out := make([]byte, 0, numBlocks*hashLen)
	var blockIdx [4]byte
	for block := 1; block <= numBlocks; block++ {
		binary.BigEndian.PutUint32(blockIdx[:], uint32(block))
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		mac.Write(blockIdx[:])
		u := mac.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iter; i++ {
			u = prf(password, u)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

// HashRemotePassword generates a salted PBKDF2-HMAC-SHA256 hash for remote dashboard login.
func HashRemotePassword(password string) (hashHex, saltHex string, err error) {
	if len(password) < 6 {
		return "", "", fmt.Errorf("password remote minimal 6 karakter")
	}
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", "", err
	}
	dk := pbkdf2SHA256([]byte(password), salt[:], pbkdf2Iterations, 32)
	return hex.EncodeToString(dk), hex.EncodeToString(salt[:]), nil
}

// VerifyRemotePassword verifies a candidate password against stored hashHex & saltHex in constant time.
func VerifyRemotePassword(password, hashHex, saltHex string) bool {
	if password == "" || hashHex == "" || saltHex == "" {
		return false
	}
	salt, err := hex.DecodeString(saltHex)
	if err != nil || len(salt) < 8 {
		return false
	}
	want, err := hex.DecodeString(hashHex)
	if err != nil || len(want) != 32 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, pbkdf2Iterations, 32)
	return subtle.ConstantTimeCompare(got, want) == 1
}

type remoteSession struct {
	Token     string
	IP        string
	UserAgent string
	CreatedAt time.Time
	ExpiresAt time.Time
}

type loginFailTracker struct {
	Count       int
	WindowStart time.Time
	LockedUntil time.Time
}

// SessionManager manages in-memory remote dashboard sessions and per-IP brute-force protection.
type SessionManager struct {
	mu       sync.Mutex
	sessions map[string]*remoteSession
	fails    map[string]*loginFailTracker
}

func NewSessionManager() *SessionManager {
	return &SessionManager{
		sessions: make(map[string]*remoteSession),
		fails:    make(map[string]*loginFailTracker),
	}
}

func clientIPFromAddr(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	return strings.Trim(strings.TrimSpace(host), "[]")
}

func (sm *SessionManager) CheckRateLimit(ip string, now time.Time) (blocked bool, retrySec int) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	tr, ok := sm.fails[ip]
	if !ok {
		return false, 0
	}
	if now.Before(tr.LockedUntil) {
		rem := int(tr.LockedUntil.Sub(now).Seconds())
		if rem < 1 {
			rem = 1
		}
		return true, rem
	}
	return false, 0
}

func (sm *SessionManager) RecordFailure(ip string, now time.Time) (blocked bool, retrySec int) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	tr, ok := sm.fails[ip]
	if !ok || now.Sub(tr.WindowStart) > 5*time.Minute {
		tr = &loginFailTracker{WindowStart: now}
		sm.fails[ip] = tr
	}
	tr.Count++
	if tr.Count >= maxLoginFailures {
		tr.LockedUntil = now.Add(loginLockoutDur)
		tr.Count = 0
		return true, int(loginLockoutDur.Seconds())
	}
	return false, 0
}

func (sm *SessionManager) ResetFailures(ip string) {
	sm.mu.Lock()
	delete(sm.fails, ip)
	sm.mu.Unlock()
}

func (sm *SessionManager) CreateSession(ip, ua string, now time.Time) (string, time.Time) {
	var b [32]byte
	_, _ = rand.Read(b[:])
	tok := hex.EncodeToString(b[:])
	exp := now.Add(sessionTTL)
	sm.mu.Lock()
	defer sm.mu.Unlock()
	// Prune expired sessions lazily
	for k, s := range sm.sessions {
		if !now.Before(s.ExpiresAt) {
			delete(sm.sessions, k)
		}
	}
	sm.sessions[tok] = &remoteSession{
		Token:     tok,
		IP:        ip,
		UserAgent: ua,
		CreatedAt: now,
		ExpiresAt: exp,
	}
	return tok, exp
}

func (sm *SessionManager) ValidateRequest(r *http.Request, now time.Time) bool {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return false
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sess, ok := sm.sessions[c.Value]
	if !ok {
		return false
	}
	if !now.Before(sess.ExpiresAt) {
		delete(sm.sessions, c.Value)
		return false
	}
	return true
}

func (sm *SessionManager) DeleteFromRequest(r *http.Request) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return
	}
	sm.mu.Lock()
	delete(sm.sessions, c.Value)
	sm.mu.Unlock()
}

func (sm *SessionManager) ClearAll() int {
	sm.mu.Lock()
	n := len(sm.sessions)
	sm.sessions = make(map[string]*remoteSession)
	sm.mu.Unlock()
	return n
}

func (sm *SessionManager) ActiveCount(now time.Time) int {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	n := 0
	for k, s := range sm.sessions {
		if !now.Before(s.ExpiresAt) {
			delete(sm.sessions, k)
			continue
		}
		n++
	}
	return n
}

// isStrictLocalOnlyPath returns true for sensitive endpoints that MUST NEVER be reachable from non-loopback
// clients even after remote authentication (preserving Zero-Cookie and local-control guarantees).
func isStrictLocalOnlyPath(path string) bool {
	switch path {
	case "/api/accounts/export",
		"/api/vault/backup",
		"/api/vault/restore",
		"/api/vault/backups/restore",
		"/api/vault/change-passcode",
		"/api/vault/migrate-portable",
		"/api/vault/open-folder",
		"/api/cluster/push-vault",
		"/api/auth/config",
		"/api/system/handoff",
		"/api/system/restart-admin",
		"/api/system/apply-update",
		"/api/system/download-update",
		"/api/shutdown":
		return true
	default:
		return false
	}
}

// isRemotePublicPath returns true for static web assets and login endpoints needed before authentication.
func isRemotePublicPath(path string) bool {
	if !strings.HasPrefix(path, "/api/") {
		return true // index.html, style.css, app.js
	}
	switch path {
	case "/api/auth/status", "/api/auth/login", "/api/auth/logout":
		return true
	default:
		return false
	}
}
