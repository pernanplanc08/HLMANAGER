package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roscale64/internal/config"
)

func TestGenerateAutoExecLuaAndRichIngest(t *testing.T) {
	lua := GenerateAutoExecLua(17964, "auto", "Rain")
	if strings.Contains(lua, "%!") {
		t.Fatalf("fmt.Sprintf formatting artifact found in generated Lua:\n%s", lua)
	}
	for _, want := range []string{
		`http://127.0.0.1:17964/api/telemetry`,
		`117419079466193`,
		`rain per hour`,
		`exp per hour`,
		`boost tickets running`,
		`aoi capsule points`,
		`isReallyVisible`,
		`parsePureNumber`,
		`findNearbyLabels`,
		`TELE_VER = "3.4.1"`,
	} {
		if !strings.Contains(lua, want) {
			t.Fatalf("expected generated Lua to contain %q", want)
		}
	}

	dir := t.TempDir()
	path, err := InstallAutoExecLoader(dir, 17964)
	if err != nil {
		t.Fatalf("InstallAutoExecLoader failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "http://127.0.0.1:17964/api/telemetry/script.lua") {
		t.Fatalf("unexpected loader content at %s: %v", filepath.Base(path), err)
	}

	store := config.NewStore(dir)
	mgr := NewManager(store)
	curr := 179789.0
	rate := 90711.0
	gained := 138729.0
	expH := 364231.0
	lvl := 19
	qDone := 1
	fps := 59.0
	sec := int64(274)
	got := mgr.Ingest(IngestPayload{
		Username:      "FERGRESTA",
		Currency:      &curr,
		CurrencyLabel: "Rain",
		RatePerHour:   &rate,
		Gained:        &gained,
		ExpPerHour:    &expH,
		Level:         &lvl,
		ETA:           "10m",
		Activity:      "Talking to Shark",
		QuestsDone:    &qDone,
		Quest:         "No quest",
		BoostTickets:  "4/16",
		CapsulePoints: "Needs player level 25",
		SessionSec:    &sec,
		FPS:           &fps,
	}, "api")

	if got.Currency != 179789 || got.CurrencyLabel != "Rain" || got.ExpPerHour != 364231 ||
		got.Activity != "Talking to Shark" || got.QuestsDone != 1 || got.BoostTickets != "4/16" ||
		got.CapsulePoints != "Needs player level 25" || got.SessionSec != 274 {
		t.Fatalf("rich telemetry ingest mismatch: %+v", got)
	}
}
