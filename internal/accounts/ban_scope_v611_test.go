package accounts

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/optimizer"
)

func TestCheckUserPlatformBannedTransient429AndScopes(t *testing.T) {
	dir := t.TempDir()
	store := config.NewStore(dir)
	eng := optimizer.NewEngine(store)
	v := NewVault(dir, store, eng, mutex.NewHolder())

	var statusCode int
	var respBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statusCode)
		_, _ = w.Write([]byte(respBody))
	}))
	defer srv.Close()
	v.authCheckURL = srv.URL

	// 1) HTTP 429 rate-limit must NOT falsely return "game" — must return "" so retry runs!
	statusCode = http.StatusTooManyRequests
	respBody = `{"errors":[{"code":0,"message":"Too many requests"}]}`
	if got := v.CheckUserPlatformBanned(12345, "fake_cookie_value_123456789012345678901234567890"); got != "" {
		t.Fatalf("expected empty scope on HTTP 429, got %q", got)
	}

	// 2) HTTP 401 dead/platform-banned cookie must return "roblox"
	statusCode = http.StatusUnauthorized
	respBody = `{"errors":[{"code":0,"message":"Authorization has been denied"}]}`
	if got := v.CheckUserPlatformBanned(12345, "fake_cookie_value_123456789012345678901234567890"); got != "roblox" {
		t.Fatalf("expected roblox scope on HTTP 401, got %q", got)
	}

	// 3) HTTP 200 authenticated user confirms cookie is alive on platform -> true "game" ban
	statusCode = http.StatusOK
	respBody = `{"id":12345,"name":"farmAcc01","displayName":"Farm"}`
	if got := v.CheckUserPlatformBanned(12345, "fake_cookie_value_123456789012345678901234567890"); got != "game" {
		t.Fatalf("expected game scope on HTTP 200 valid cookie, got %q", got)
	}
}
