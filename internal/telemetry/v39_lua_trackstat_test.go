package telemetry

import (
	"strings"
	"testing"

	"roscale64/internal/config"
)

func TestLuaErrorPromptHookAndAutoClear(t *testing.T) {
	store := config.NewStore(t.TempDir())
	mgr := NewManager(store)

	fps := 30.0
	ping := 65
	players := 14
	stuck := false
	mgr.Ingest(IngestPayload{
		Username:      "FarmerAlpha",
		UserID:        1001,
		PlaceID:       "117419079466193",
		ServerJobID:   "job-abc-123",
		FPS:           &fps,
		PingMs:        &ping,
		ServerPlayers: &players,
		AfkStuck:      &stuck,
		ScriptVer:     "3.9.0",
		Stats: map[string]string{
			"Coins":         "1.25M",
			"Gems":          "450",
			"SecretCookie":  "_|WARNING:-DO-NOT-SHARE-THIS|--abc123",
			"Notes":         "token _|WARNING:-DO-NOT-SHARE-THIS|--xyz999",
		},
	}, "api")

	got := mgr.Get("FarmerAlpha", 1001, 0)
	if got == nil {
		t.Fatalf("expected telemetry entry")
	}
	if !got.LiveHealthy || got.PingMs != 65 || got.ServerPlayers != 14 || got.PlaceID != "117419079466193" {
		t.Fatalf("unexpected healthy telemetry: %+v", got)
	}
	if got.Stats["Coins"] != "1.25M" || got.Stats["Gems"] != "450" {
		t.Fatalf("expected universal stats Coins/Gems, got %+v", got.Stats)
	}
	if _, leaked := got.Stats["SecretCookie"]; leaked {
		t.Fatalf("sensitive cookie key must be stripped from Stats")
	}
	if strings.Contains(got.Stats["Notes"], "DO-NOT-SHARE-THIS") {
		t.Fatalf("cookie value must be redacted from Stats: %q", got.Stats["Notes"])
	}

	// Simulate Presence API lagging behind (still InGame=2) while Lua immediately catches a script ban via Kick 267
	mgr.mu.Lock()
	mgr.byUser["farmeralpha"].PresenceType = 2
	mgr.mu.Unlock()

	mgr.Ingest(IngestPayload{
		EventType:       "error_prompt",
		Username:        "FarmerAlpha",
		UserID:          1001,
		LuaErrorCode:    "267",
		LuaErrorTitle:   "Disconnected",
		LuaErrorMessage: "You were kicked from this experience: Permanently Banned for exploiting (Error Code: 267)",
		ScriptVer:       "3.9.0",
	}, "api")

	afterBan := mgr.Get("FarmerAlpha", 1001, 0)
	if afterBan.LogErrorKind != "banned" {
		t.Fatalf("expected script ban via 267 to classify as banned, got kind=%q label=%q", afterBan.LogErrorKind, afterBan.LogError)
	}
	if afterBan.LiveHealthy {
		t.Fatalf("expected LiveHealthy=false immediately after Lua error_prompt")
	}

	// Simulate fresh healthy session heartbeat resuming -> clears Lua error state
	mgr.Ingest(IngestPayload{
		EventType: "heartbeat",
		Username:  "FarmerAlpha",
		UserID:    1001,
		FPS:       &fps,
		ScriptVer: "3.9.0",
	}, "api")

	recovered := mgr.Get("FarmerAlpha", 1001, 0)
	if recovered.LogError != "" || !recovered.LiveHealthy {
		t.Fatalf("expected Lua error cleared on fresh healthy heartbeat, got err=%q live=%v", recovered.LogError, recovered.LiveHealthy)
	}
}

func TestGenerateAutoExecLuaV39ContainsHooksAndTrackStat(t *testing.T) {
	src := GenerateAutoExecLua(17964, "auto", "Beli")
	mustContain := []string{
		`local TELE_VER = "4.0.0"`,
		`GuiService`,
		`ErrorMessageChanged`,
		`RobloxPromptGui`,
		`eventType = "error_prompt"`,
		`readUniversalStats`,
		`pingMs = readPingMs()`,
		`serverPlayers = #Players:GetPlayers()`,
		`payload.afkStuck`,
		`local CUSTOM_KEY = "Beli"`,
	}
	for _, tok := range mustContain {
		if !strings.Contains(src, tok) {
			t.Fatalf("expected v3.9 Lua script to contain %q", tok)
		}
	}
}
