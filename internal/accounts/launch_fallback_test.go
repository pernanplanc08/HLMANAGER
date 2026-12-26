package accounts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/optimizer"
)

func TestBuildRobloxLaunchParamsAndDirectArgs(t *testing.T) {
	p, err := BuildRobloxLaunchParams("TICKET123", "https://www.roblox.com/games/117419079466193/Game?privateServerLinkCode=abc_99", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(p.URI, "roblox-player:1+launchmode:play+gameinfo:TICKET123") {
		t.Fatalf("unexpected URI: %s", p.URI)
	}
	if !strings.Contains(p.LauncherURL, "placeId=117419079466193") || !strings.Contains(p.LauncherURL, "linkCode=abc_99") {
		t.Fatalf("unexpected LauncherURL: %s", p.LauncherURL)
	}
	if p.BrowserTrackerID == "" || p.LaunchTimeMs <= 0 {
		t.Fatalf("expected non-empty tracker and launchTime, got %+v", p)
	}

	playerArgs := BuildDirectRobloxArgs("player", "TICKET123", p)
	joined := strings.Join(playerArgs, " ")
	for _, want := range []string{"--play", "-t TICKET123", "-j " + p.LauncherURL, "-b " + p.BrowserTrackerID, "--launchtime="} {
		if !strings.Contains(joined, want) {
			t.Fatalf("direct player args missing %q: %v", want, playerArgs)
		}
	}

	launcherArgs := BuildDirectRobloxArgs("launcher", "TICKET123", p)
	if len(launcherArgs) != 1 || launcherArgs[0] != p.URI {
		t.Fatalf("expected bootstrapper launcher args [%s], got %v", p.URI, launcherArgs)
	}
}

func TestFindNewestRobloxExecutableCustomPath(t *testing.T) {
	dir := t.TempDir()
	fakeExe := filepath.Join(dir, "RobloxPlayerBeta.exe")
	if err := os.WriteFile(fakeExe, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	gotPath, kind := optimizer.FindNewestRobloxExecutable(dir)
	if gotPath != fakeExe || kind != "player" {
		t.Fatalf("expected (%s, player), got (%s, %s)", fakeExe, gotPath, kind)
	}

	fakeStrap := filepath.Join(dir, "Bloxstrap.exe")
	if err := os.WriteFile(fakeStrap, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	gotStrap, strapKind := optimizer.FindNewestRobloxExecutable(fakeStrap)
	if gotStrap != fakeStrap || strapKind != "launcher" {
		t.Fatalf("expected (%s, launcher), got (%s, %s)", fakeStrap, gotStrap, strapKind)
	}
}

func TestExecutorCompanionModeGuardsDirectWave(t *testing.T) {
	dir := t.TempDir()
	store := config.NewStore(dir)
	_ = store.Update(func(c *config.Config) {
		c.ExecutorCompanionMode = true
	})
	eng := optimizer.NewEngine(store)
	v := NewVault(dir, store, eng, mutex.NewHolder())
	err := v.StartDirectWave(DirectWaveRequest{
		AccountIDs: []string{"acc-1"},
		PlaceID:    "12345",
	})
	if err == nil || !strings.Contains(err.Error(), "Executor Companion") {
		t.Fatalf("expected Executor Companion guard error, got: %v", err)
	}
}
