package telemetry

import (
	"testing"
	"time"
)

func TestParseRobloxLogContent_NoFalseBanOnBenign600(t *testing.T) {
	cases := []struct {
		name string
		log  string
	}{
		{
			name: "GameJoin UUID and port containing 600",
			log: `2026-12-26T10:00:00Z [FLog::Output] Joining game '11111111-2222-3333-4444-555555556000' place 987654321
2026-12-26T10:00:02Z [FLog::GameJoinUtil] GameJoin response received: {"joinAttemptId":"abc-600-def","maxPlayers":600,"port":56001,"latencyMs":600}`,
		},
		{
			name: "Disconnect timeout mentioning 6000ms",
			log: `2026-12-26T10:00:00Z [FLog::Output] Joining game '11111111-2222-3333-4444-555555555555' place 987654321
2026-12-26T10:05:00Z [FLog::Network] Lost connection with reason : Timeout after 6000ms waiting for heartbeat`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := parseRobloxLogContent(tc.log)
			if res.ErrorKind == "banned" {
				t.Fatalf("false positive banned detected: code=%q label=%q reason=%q", res.ErrorCode, res.LastError, res.ErrorReason)
			}
		})
	}
}

func TestParseRobloxLogContent_GenuineBan600StillDetected(t *testing.T) {
	log := `2026-12-26T10:00:00Z [FLog::Output] Joining game '11111111-2222-3333-4444-555555555555' place 987654321
2026-12-26T10:00:04Z [FLog::Error] ErrorPrompt: You were banned from this experience. Moderation message: Exploiting (Error Code: 600)`
	res := parseRobloxLogContent(log)
	if res.ErrorKind != "banned" || res.ErrorCode != "600" {
		t.Fatalf("expected banned 600, got kind=%q code=%q label=%q", res.ErrorKind, res.ErrorCode, res.LastError)
	}
}

func TestManagerGet_RejectsCrossUserPIDMismatchAndLiveOverride(t *testing.T) {
	m := &Manager{
		byUser:         make(map[string]*AccountTelemetry),
		byUserID:       make(map[int64]*AccountTelemetry),
		logByPID:       make(map[uint32]*LogScanResult),
		logByUserID:    make(map[int64]*LogScanResult),
		logByUsername:  make(map[string]*LogScanResult),
		placeNameCache: make(map[string]string),
	}

	// PID 4242 mistakenly mapped to UserB's banned log
	m.logByPID[4242] = &LogScanResult{
		PID:       4242,
		UserID:    222222,
		Username:  "UserB",
		LastError: "BANNED (600)",
		ErrorCode: "600",
		ErrorKind: "banned",
		LogPath:   "log_user_b.log",
		UpdatedAt: time.Now(),
	}

	// Querying UserA (111111) with PID 4242 must NOT inherit UserB's ban!
	gotA := m.Get("UserA", 111111, 4242)
	if gotA != nil && gotA.LogErrorKind == "banned" {
		t.Fatalf("UserA inherited UserB's ban from mismatched logByPID")
	}

	// Now suppose UserB has fresh live Lua telemetry (FPS > 0) -> must override stale ban log!
	fps := 15.0
	m.Ingest(IngestPayload{Username: "UserB", UserID: 222222, FPS: &fps, ScriptVer: "3.4.2"}, "api")
	gotB := m.Get("UserB", 222222, 4242)
	if gotB == nil || !gotB.LiveHealthy {
		t.Fatalf("expected UserB LiveHealthy=true")
	}
	if gotB.LogErrorKind == "banned" {
		t.Fatalf("expected fresh live Lua telemetry (FPS>0) to override stale ban log")
	}
}
