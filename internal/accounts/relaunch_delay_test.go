package accounts

import (
	"testing"

	"roscale64/internal/config"
)

func TestEffectiveRecycleMinutesAndDelayPicker(t *testing.T) {
	// Minutes takes precedence over legacy hours
	cfg := config.Default()
	cfg.ScheduledRecycleHours = 3
	if got := EffectiveRecycleMinutes(cfg); got != 180 {
		t.Fatalf("expected 180 min from legacy 3h, got %d", got)
	}
	cfg.ScheduledRecycleMinutes = 60
	if got := EffectiveRecycleMinutes(cfg); got != 60 {
		t.Fatalf("expected 60 min override, got %d", got)
	}

	// Fixed custom delay (e.g. 12s)
	cfg.RelaunchDelayMode = "fixed"
	cfg.RelaunchDelayMinSec = 12
	cfg.RelaunchDelayMaxSec = 30
	for i := 0; i < 10; i++ {
		sec, lbl := PickRelaunchDelaySec(cfg)
		if sec != 12 || lbl != "custom 12 dtk" {
			t.Fatalf("expected fixed 12s, got %d (%s)", sec, lbl)
		}
	}

	// Random delay within [10, 30]
	cfg.RelaunchDelayMode = "random"
	cfg.RelaunchDelayMinSec = 10
	cfg.RelaunchDelayMaxSec = 30
	seen := make(map[int]bool)
	for i := 0; i < 60; i++ {
		sec, _ := PickRelaunchDelaySec(cfg)
		if sec < 10 || sec > 30 {
			t.Fatalf("random delay out of [10,30] bounds: %d", sec)
		}
		seen[sec] = true
	}
	if len(seen) < 4 {
		t.Fatalf("expected varied random delays in [10,30], only saw %v", seen)
	}
}
