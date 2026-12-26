package telemetry

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roscale64/internal/config"
)

func TestParseRobloxLog_Ban600ThaiAndEnglish(t *testing.T) {
	logTxt := `
2026-12-26T10:00:01.000Z [FLog::Output] "userId": 12274389360, "userName": "atom1c_Edge"
2026-12-26T10:00:05.000Z [FLog::Output] Joining game '11111111-2222-3333-4444-555555555555' place 16732694052
2026-12-26T10:01:12.000Z [FLog::Error] GuiService::ErrorPrompt คุณถูกแบนโดยประสบการณ์นี้หรือผู้กลั่นกรอง: You created or used an account to avoid an enforcement action taken against (รหัสข้อผิดพลาด: 600)
`
	res := parseRobloxLogContent(logTxt)
	if res.UserID != 12274389360 {
		t.Fatalf("expected UserID 12274389360, got %d", res.UserID)
	}
	if res.PlaceID != "16732694052" {
		t.Fatalf("expected PlaceID 16732694052, got %q", res.PlaceID)
	}
	if res.ErrorCode != "600" || res.ErrorKind != "banned" || res.LastError != "BANNED (600)" {
		t.Fatalf("expected BANNED (600), got code=%q kind=%q err=%q", res.ErrorCode, res.ErrorKind, res.LastError)
	}
	if !strings.Contains(strings.ToLower(res.ErrorReason), "enforcement") {
		t.Fatalf("expected enforcement reason, got %q", res.ErrorReason)
	}
}

func TestParseRobloxLog_ReconnectAndChronologicalClear(t *testing.T) {
	// 1) Error after Join -> detected as reconnect 277
	dcLog := `
2026-12-26T10:00:05.000Z Joining game '11111111-2222-3333-4444-555555555555' place 2753915549
2026-12-26T10:12:00.000Z [FLog::Network] Connection lost (Error Code: 277)
`
	res1 := parseRobloxLogContent(dcLog)
	if res1.ErrorCode != "277" || res1.ErrorKind != "reconnect" || res1.LastError != "RECONNECT (277)" {
		t.Fatalf("expected RECONNECT (277), got %+v", res1)
	}

	// 2) Newer Join AFTER Error 277 -> error must be cleared automatically!
	rejoinedLog := dcLog + "\n2026-12-26T10:12:30.000Z Joining game 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee' place 2753915549\n"
	res2 := parseRobloxLogContent(rejoinedLog)
	if res2.LastError != "" || res2.ErrorCode != "" || res2.ErrorKind != "" {
		t.Fatalf("expected error cleared after newer join, got %+v", res2)
	}
	if res2.ServerJobID != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" {
		t.Fatalf("expected updated ServerJobID, got %q", res2.ServerJobID)
	}
}

func TestReadHeadAndTail_LargeLogPreservesUserIDAndTailBan(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "big_roblox.log")

	head := `2026-12-26T08:00:01Z "userId": 99887766, "userName": "volt_user"` + "\n" +
		`2026-12-26T08:00:03Z Joining game '11111111-2222-3333-4444-555555555555' place 12345678` + "\n"
	filler := strings.Repeat("2026-12-26T09:00:00Z [FLog::Output] heartbeat ok noise line\n", 4000) // >220 KB
	tail := "\n2026-12-26T10:00:00Z [FLog::Error] ErrorCode: 600 You were banned from this experience\n"

	if err := os.WriteFile(logFile, []byte(head+filler+tail), 0o600); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	combined := readHeadAndTail(logFile, 64*1024, 64*1024)
	res := parseRobloxLogContent(combined)
	if res.UserID != 99887766 || res.PlaceID != "12345678" {
		t.Fatalf("head metadata lost on large log: %+v", res)
	}
	if res.ErrorKind != "banned" || res.ErrorCode != "600" {
		t.Fatalf("tail error 600 lost on large log: %+v", res)
	}
}

func TestPlaceNameResolverAndSelfPresenceFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/universes/"):
			_, _ = w.Write([]byte(`{"universeId": 777}`))
		case strings.HasPrefix(r.URL.Path, "/games"):
			_, _ = w.Write([]byte(`{"data":[{"name":"Fisch [UPD]"}]}`))
		case r.URL.Path == "/presence":
			if strings.Contains(r.Header.Get("Cookie"), "SELF_COOKIE_UID2") {
				_, _ = w.Write([]byte(`{"userPresences":[{"userId":2,"userPresenceType":2,"lastLocation":"Playing","placeId":16732694052}]}`))
			} else {
				_, _ = w.Write([]byte(`{"userPresences":[{"userId":2,"userPresenceType":2,"lastLocation":"Playing"}]}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := config.NewStore(t.TempDir())
	mgr := NewManager(store)
	mgr.presenceURL = srv.URL + "/presence"
	mgr.universeAPIURL = srv.URL + "/universes/%s"
	mgr.gamesAPIURL = srv.URL + "/games?universeIds=%d"
	mgr.SetCookieLookup(func(uid int64) string {
		if uid == 2 {
			return "SELF_COOKIE_UID2"
		}
		return ""
	})

	// Initial batch poll with another account's cookie returns generic "Playing" and no placeId
	mgr.PollPresence([]int64{2}, "OTHER_COOKIE")
	// Self-presence fallback fetches uid 2 with its own cookie, obtains placeId, and resolves real game title!
	mgr.pollSelfPresenceForMissingLocations([]int64{2})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got := mgr.Get("", 2, 0)
		if got != nil && got.GameName == "Fisch [UPD]" && got.LastLocation == "Fisch [UPD]" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	got := mgr.Get("", 2, 0)
	t.Fatalf("expected resolved GameName 'Fisch [UPD]', got %+v", fmt.Sprintf("%+v", got))
}

func TestNoFalsePositiveReconnectOnNormalLogsOrActiveInGame(t *testing.T) {
	// 1) Normal Roblox runtime log containing Client:Disconnect & VoiceChat Connection lost must NOT flag 277!
	normalLog := `
2026-12-26T10:00:01Z Joining game '11111111-2222-3333-4444-555555555555' place 16732694052
2026-12-26T10:05:12Z [FLog::VoiceChat] Connection lost to voice relay, reconnecting...
2026-12-26T10:08:44Z [FLog::Network] Client:Disconnect signal cleanup complete
2026-12-26T10:09:10Z [FLog::Http] statusCode: 277 internal metric
`
	res := parseRobloxLogContent(normalLog)
	if res.LastError != "" || res.ErrorCode != "" {
		t.Fatalf("normal Roblox log falsely triggered error: %+v", res)
	}

	// 2) Even if a real disconnect error exists in log, PresenceType == 2 (confirmed In-Game) must NOT report it!
	store := config.NewStore(t.TempDir())
	mgr := NewManager(store)
	mgr.mu.Lock()
	mgr.byUserID[42] = &AccountTelemetry{UserID: 42, PresenceType: 2, LastLocation: "Raycity RB"}
	mgr.logByPID[9001] = &LogScanResult{
		PID:       9001,
		UserID:    42,
		LastError: "RECONNECT (277)",
		ErrorCode: "277",
		ErrorKind: "reconnect",
		UpdatedAt: time.Now(),
	}
	mgr.mu.Unlock()

	live := mgr.Get("", 42, 9001)
	if live == nil || live.LogError != "" {
		t.Fatalf("expected no LogError while PresenceType == 2 (In-Game), got %+v", live)
	}

	// 3) Once Presence drops to 0 (Offline), the real disconnect error IS surfaced!
	mgr.mu.Lock()
	mgr.byUserID[42].PresenceType = 0
	mgr.mu.Unlock()

	offline := mgr.Get("", 42, 9001)
	if offline == nil || offline.LogError != "RECONNECT (277)" {
		t.Fatalf("expected RECONNECT (277) once PresenceType drops to 0, got %+v", offline)
	}
}

func TestParseRobloxLog_2026FLogBanByExperienceAndOfflineClear(t *testing.T) {
	log2026 := `
2026-12-26T10:00:01Z,0.100,1a2b,6 [FLog::Output] authenticatedUserId=12274389360
2026-12-26T10:00:05Z,4.100,1a2b,6 [FLog::Output] ! Joining game '11111111-2222-3333-4444-555555555555' place 16732694052 at 10.1.2.3
2026-12-26T11:30:10Z,5400.0,1a2b,7 [FLog::Network] Client has been disconnected with reason: You were banned by this experience or its moderators. Moderation message: CHEATING (Error Code: 600)
2026-12-26T11:30:10Z,5400.1,1a2b,6 [FLog::Output] Session Transition FSM: Error Occurred.
`
	res := parseRobloxLogContent(log2026)
	if res.UserID != 12274389360 {
		t.Fatalf("expected UserID 12274389360, got %d", res.UserID)
	}
	if res.ErrorKind != "banned" || res.ErrorCode != "600" || res.LastError != "BANNED (600)" {
		t.Fatalf("expected BANNED (600), got %+v", res)
	}
	if !strings.Contains(res.ErrorReason, "CHEATING") {
		t.Fatalf("expected moderation reason CHEATING, got %q", res.ErrorReason)
	}

	// Verify offline account with NO error clears stale GameName from old log
	store := config.NewStore(t.TempDir())
	mgr := NewManager(store)
	mgr.mu.Lock()
	mgr.placeNameCache["16732694052"] = "Raycity RB"
	mgr.byUserID[99] = &AccountTelemetry{UserID: 99, PresenceType: 0, PresenceUpdatedAt: "19:00:00"}
	mgr.logByUserID[99] = &LogScanResult{UserID: 99, PlaceID: "16732694052", UpdatedAt: time.Now()}
	mgr.mu.Unlock()

	got := mgr.Get("", 99, 0)
	if got == nil || got.GameName != "" || got.LastLocation != "" {
		t.Fatalf("expected empty GameName when Presence confirms offline with no error, got %+v", got)
	}
}

func TestV32_PIDCreationTimeLogMatchingAndGameJoinBan(t *testing.T) {
	// 1) Parse UTC timestamp from real Windows Roblox Player log filenames
	ts1, ok1 := parseRobloxLogTimestamp("0.715.0.7150610_20261226T121530Z_Player_3A9F2_last.log")
	if !ok1 || ts1.Format("20060102T150405Z") != "20261226T121530Z" {
		t.Fatalf("expected parsed timestamp 20261226T121530Z, got %v (ok=%v)", ts1, ok1)
	}
	if _, okBad := parseRobloxLogTimestamp("random_debug.log"); okBad {
		t.Fatalf("expected false for non-Roblox filename")
	}

	// 2) Greedy 1-to-1 closest timestamp matching without PID collision
	base := time.Date(2026, 12, 26, 12, 15, 0, 0, time.UTC)
	files := []robloxLogFile{
		{name: "f1.log", startTS: base.Add(2 * time.Second), hasTS: true},
		{name: "f2.log", startTS: base.Add(14 * time.Second), hasTS: true},
		{name: "old.log", startTS: base.Add(-10 * time.Minute), hasTS: true},
	}
	pidStart := map[uint32]time.Time{
		1001: base,
		1002: base.Add(12 * time.Second),
	}
	matchPIDsToLogFiles([]uint32{1001, 1002}, pidStart, files)
	if files[0].pid != 1001 || files[1].pid != 1002 || files[2].pid != 0 {
		t.Fatalf("unexpected PID matching: f0=%d f1=%d f2=%d", files[0].pid, files[1].pid, files[2].pid)
	}

	// 3) GameJoin status:12 / Join Error 600 CHEATING before entering DataModel
	joinErrLog := `
2026-12-26T12:15:32Z [FLog::GameJoinUtil] GameJoin response: {"jobId":null,"status":12,"message":"You were kicked — Moderation message: CHEATING","errorCode":600}
`
	res := parseRobloxLogContent(joinErrLog)
	if res.ErrorKind != "banned" || res.ErrorCode != "600" || res.LastError != "BANNED (600)" {
		t.Fatalf("expected GameJoin status:12 to classify as BANNED (600), got %+v", res)
	}
	if !strings.Contains(strings.ToUpper(res.ErrorReason), "CHEATING") {
		t.Fatalf("expected CHEATING in reason, got %q", res.ErrorReason)
	}

	// 4) Persistent place-cache.json + GetRawLogTail zero-cookie redaction
	appDir := t.TempDir()
	cacheFile := filepath.Join(appDir, "place-cache.json")
	_ = os.WriteFile(cacheFile, []byte(`{"117419079466193":"Raycity RB"}`), 0o600)

	store := config.NewStore(appDir)
	mgr := NewManager(store)
	mgr.SetAppDir(appDir)
	if gotName := mgr.EnsurePlaceName("117419079466193"); gotName != "Raycity RB" {
		t.Fatalf("expected persistent place-cache hit 'Raycity RB', got %q", gotName)
	}

	logPath := filepath.Join(appDir, "sample_roblox.log")
	rawLog := "line1 normal ok\nline2 .ROBLOSECURITY=_|WARNING:-DO-NOT-SHARE-THIS.--SECRET1234567890\nline3 Error Code: 600 CHEATING\n"
	_ = os.WriteFile(logPath, []byte(rawLog), 0o600)
	mgr.mu.Lock()
	mgr.logByPID[7777] = &LogScanResult{PID: 7777, LogPath: logPath, UpdatedAt: time.Now()}
	mgr.mu.Unlock()

	fname, lines := mgr.GetRawLogTail("", 0, 7777, 10)
	if fname != "sample_roblox.log" || len(lines) != 3 {
		t.Fatalf("unexpected GetRawLogTail result: file=%q lines=%v", fname, lines)
	}
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "SECRET1234567890") || strings.Contains(joined, "DO-NOT-SHARE-THIS") {
		t.Fatalf("GetRawLogTail leaked secret cookie in log output: %s", joined)
	}
}

