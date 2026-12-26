package telemetry

import (
	"os"
	"path/filepath"
	"testing"

	"roscale64/internal/config"
)

func TestTelemetryIngestAndFolderWatcher(t *testing.T) {
	tmp := t.TempDir()
	store := config.NewStore(tmp)
	mgr := NewManager(store)

	// 1. Direct API ingest with auto FPS average & currency tracking
	c1 := 10000.0
	fps1 := 60.0
	lvl := 15
	pct := 26.0
	mgr.Ingest(IngestPayload{
		Username:      "hardlinegame14837",
		Currency:      &c1,
		CurrencyLabel: "Rain",
		Level:         &lvl,
		LevelPct:      &pct,
		ETA:           "7m",
		FPS:           &fps1,
		Quest:         "Derix",
	}, "api")

	c2 := 240027.0
	fps2 := 56.0
	rate := 159406.0
	gained := 214360.0
	mgr.Ingest(IngestPayload{
		Username:    "hardlinegame14837",
		Currency:    &c2,
		RatePerHour: &rate,
		Gained:      &gained,
		FPS:         &fps2,
	}, "api")

	got := mgr.Get("hardlinegame14837", 0, 0)
	if got == nil || got.Currency != 240027 || got.Level != 15 || got.AvgFPS != 58 || got.Quest != "Derix" {
		t.Fatalf("unexpected telemetry: %+v", got)
	}

	// 2. Folder watcher with flexible JSON map
	watchDir := filepath.Join(tmp, "watch")
	_ = os.MkdirAll(watchDir, 0o755)
	sampleJSON := `{
		"hardlinegame38990": {
			"rain": 32632,
			"rainPerHour": 63780,
			"gained": 27218,
			"lv": 11,
			"levelPct": 95,
			"fps": 16,
			"avgFps": 14,
			"quest": "Travelling to t2"
		}
	}`
	if err := os.WriteFile(filepath.Join(watchDir, "status.json"), []byte(sampleJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	hits := mgr.ScanFolder(watchDir)
	if hits != 1 {
		t.Fatalf("expected 1 folder hit, got %d", hits)
	}
	got2 := mgr.Get("hardlinegame38990", 0, 0)
	if got2 == nil || got2.Currency != 32632 || got2.Level != 11 || got2.AvgFPS != 14 || got2.Quest != "Travelling to t2" {
		t.Fatalf("unexpected folder telemetry: %+v", got2)
	}
}
