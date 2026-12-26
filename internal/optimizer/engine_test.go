package optimizer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roscale64/internal/config"
)

func TestSanitizeLogMessage(t *testing.T) {
	raw := "Error auth .ROBLOSECURITY=_|WARNING:-DO-NOT-SHARE-THIS.secret12345; Authorization: Bearer hlm_abcdef1234567890 passcode=mysecret99 token=ghp_1234567890abcd"
	clean := SanitizeLogMessage(raw)
	for _, forbidden := range []string{"secret12345", "hlm_abcdef1234567890", "mysecret99", "ghp_1234567890abcd"} {
		if strings.Contains(clean, forbidden) {
			t.Fatalf("expected %q to be redacted in log: %s", forbidden, clean)
		}
	}
	if !strings.Contains(clean, "[REDACTED_COOKIE]") || !strings.Contains(clean, "[REDACTED_TOKEN]") {
		t.Fatalf("expected redaction markers in: %s", clean)
	}
}

func TestRotatingFileLogger(t *testing.T) {
	dir := t.TempDir()
	store := config.NewStore(dir)
	eng := NewEngine(store)
	eng.SetLogDir(dir)
	// Use tiny threshold to trigger rotation quickly in test
	eng.mu.Lock()
	eng.maxLogBytes = 128
	eng.mu.Unlock()

	if eng.LogFilePath() != filepath.Join(dir, "logs", "hlmanager.log") {
		t.Fatalf("unexpected log file path: %s", eng.LogFilePath())
	}

	for i := 0; i < 12; i++ {
		eng.Log("info", "Baris log uji rotasi #%d dengan cookie .ROBLOSECURITY=TOPSECRETVALUE999", i)
	}

	logs := eng.GetLogs()
	if len(logs) != 12 {
		t.Fatalf("expected 12 in-memory logs, got %d", len(logs))
	}
	if strings.Contains(logs[0].Message, "TOPSECRETVALUE999") {
		t.Fatalf("in-memory log leaked cookie: %s", logs[0].Message)
	}

	raw, err := os.ReadFile(eng.LogFilePath())
	if err != nil {
		t.Fatalf("failed reading active log file: %v", err)
	}
	if strings.Contains(string(raw), "TOPSECRETVALUE999") {
		t.Fatalf("disk log leaked cookie!")
	}
	if _, err := os.Stat(eng.LogFilePath() + ".1"); err != nil {
		t.Fatalf("expected rotated log file .1 to exist: %v", err)
	}
}

func TestEngineSnapshotAndStateHelpers(t *testing.T) {
	dir := t.TempDir()
	store := config.NewStore(dir)
	eng := NewEngine(store)
	defer eng.Stop()

	snap := eng.Snapshot()
	if snap.ClientCount != 0 {
		t.Fatalf("expected 0 clients in test env, got %d", snap.ClientCount)
	}
	eng.SetGhostMode(true)
	if !eng.Snapshot().GhostModeActive {
		t.Fatalf("expected GhostModeActive=true")
	}
	eng.SetGhostMode(false)
	if eng.Snapshot().GhostModeActive {
		t.Fatalf("expected GhostModeActive=false")
	}
	// Unknown PID must NOT be throttled (startup grace invariant: IsPIDReady returns false)
	if eng.IsPIDReady(999999) {
		t.Fatalf("unknown PID should NOT be ready before startup grace")
	}
	// Mark PID as seen >30s ago -> now ready
	eng.mu.Lock()
	eng.pidStates[4242] = &pidState{firstSeen: time.Now().Add(-40 * time.Second)}
	eng.mu.Unlock()
	if !eng.IsPIDReady(4242) {
		t.Fatalf("PID past startup grace should be ready")
	}
	if cnt, err := eng.ApplyAll(); err != nil || cnt != 0 {
		t.Fatalf("expected ApplyAll=0 with no clients, got %d (%v)", cnt, err)
	}
	if restored := eng.RestoreAllProcesses(); restored != 0 {
		t.Fatalf("expected RestoreAllProcesses=0 with no clients, got %d", restored)
	}
	trimmed, _ := eng.TrimAllRAM()
	if trimmed != 0 {
		t.Fatalf("expected TrimAllRAM=0 with no clients, got %d", trimmed)
	}
	_, _, _ = eng.KernelRamSweep(false)
	_, _ = eng.SetAudioMuteAll(true)
	_ = eng.SetCoolMode(false, 100)
	_ = eng.CloseAllRoblox()
	_ = eng.AutoRenameAllWindows()
	_ = eng.GetGraphicsStatus(dir)
	if arranged, _ := eng.ArrangeWindows("mini"); arranged != 0 {
		t.Fatalf("expected ArrangeWindows=0 with no clients, got %d", arranged)
	}
	eng.backgroundTick()
}
