package telemetry

import (
	"testing"

	"roscale64/internal/config"
)

func TestV41AutoRender3DOffAndManualOverride(t *testing.T) {
	store := config.NewStore(t.TempDir())
	mgr := NewManager(store)

	// Already OFF -> should not enqueue
	if mgr.MaybeAutoRenderOff("BotA", true) {
		t.Fatal("expected false when client is already 3D Render OFF")
	}

	// 3D Render currently ON -> should enqueue render_off once
	if !mgr.MaybeAutoRenderOff("BotA", false) {
		t.Fatal("expected MaybeAutoRenderOff to enqueue render_off on first call")
	}
	cmds := mgr.DrainLuaCommands("BotA")
	if len(cmds) != 1 || cmds[0].Action != "render_off" {
		t.Fatalf("expected 1 render_off command, got %+v", cmds)
	}

	// Second call within 60s cooldown -> throttled
	if mgr.MaybeAutoRenderOff("BotA", false) {
		t.Fatal("expected cooldown to throttle repeated auto render_off within 60s")
	}

	// Manual render_on overrides auto render_off for 30m
	if !mgr.EnqueueLuaCommand("BotB", LuaCommand{Action: "render_on"}) {
		t.Fatal("expected render_on enqueue to succeed")
	}
	_ = mgr.DrainLuaCommands("BotB")
	if mgr.MaybeAutoRenderOff("BotB", false) {
		t.Fatal("expected manual render_on to suppress AutoRender3DOff for 30m")
	}

	// Verify generated Lua script includes Heartbeat FPS fallback and non-character loaded guard
	script := GenerateAutoExecLua(17964, "auto", "Rain")
	for _, want := range []string{
		"RunService.Heartbeat:Connect",
		"elseif hbCount > 0 then",
		"isGameLoaded and (statCount > 0 or payload.currency ~= nil or payload.level ~= nil)",
	} {
		if !containsStr(script, want) {
			t.Fatalf("expected generated Lua script to contain %q", want)
		}
	}
}

func containsStr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
