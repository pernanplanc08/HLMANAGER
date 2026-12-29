package telemetry

import (
	"strings"
	"testing"
	"time"

	"roscale64/internal/config"
)

func TestLuaBidirectionalCommandQueueAndV4Flags(t *testing.T) {
	store := config.NewStore(t.TempDir())
	mgr := NewManager(store)

	if mgr.EnqueueLuaCommand("FarmBot", LuaCommand{Action: "evil_exec"}) {
		t.Fatalf("disallowed lua action must be rejected")
	}
	if !mgr.EnqueueLuaCommand("FarmBot", LuaCommand{Action: "render_off"}) {
		t.Fatalf("expected render_off enqueue to succeed")
	}
	if !mgr.EnqueueLuaCommand("farmbot", LuaCommand{Action: "server_hop"}) {
		t.Fatalf("expected server_hop enqueue to succeed")
	}
	// Expired command (>120s old) should be pruned on drain
	mgr.EnqueueLuaCommand("farmbot", LuaCommand{Action: "rejoin_same", IssuedAt: time.Now().Unix() - 300})

	cmds := mgr.DrainLuaCommands("FarmBot")
	if len(cmds) != 2 {
		t.Fatalf("expected 2 fresh lua commands, got %d: %+v", len(cmds), cmds)
	}
	if cmds[0].Action != "render_off" || cmds[1].Action != "server_hop" {
		t.Fatalf("unexpected drained commands: %+v", cmds)
	}
	if again := mgr.DrainLuaCommands("FarmBot"); len(again) != 0 {
		t.Fatalf("expected empty queue after drain, got %d", len(again))
	}

	fps := 20.0
	r3d := true
	lstuck := true
	mgr.Ingest(IngestPayload{
		Username:         "FarmBot",
		UserID:           4001,
		FPS:              &fps,
		Render3DDisabled: &r3d,
		LoadingStuck:     &lstuck,
		ScriptVer:        "4.0.0",
	}, "api")

	got := mgr.Get("FarmBot", 4001, 0)
	if got == nil || !got.Render3DDisabled || !got.LoadingStuck {
		t.Fatalf("expected Render3DDisabled=true & LoadingStuck=true, got %+v", got)
	}
}

func TestGenerateAutoExecLuaV4ContainsBidirectionalHooks(t *testing.T) {
	src := GenerateAutoExecLua(17964, "auto", "Beli, Fragments")
	for _, tok := range []string{
		`local TELE_VER = "4.0.0"`,
		`TeleportService`,
		`Set3dRenderingEnabled(false)`,
		`Set3dRenderingEnabled(true)`,
		`doServerHop`,
		`executeLuaCommands`,
		`render3dDisabled`,
		`loadingStuck`,
		`reply.commands`,
	} {
		if !strings.Contains(src, tok) {
			t.Fatalf("expected v4.0 Lua script to contain %q", tok)
		}
	}
}
