package config

import (
	"path/filepath"
	"testing"
)

func TestDefaultAndStorePersistence(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	cfg := store.Get()
	if cfg.Port != 17964 {
		t.Fatalf("expected default port 17964, got %d", cfg.Port)
	}
	if cfg.RemotePort != 17965 {
		t.Fatalf("expected default remotePort 17965, got %d", cfg.RemotePort)
	}
	if !cfg.ClusterTLSEnabled || !cfg.ClusterStrictHMAC {
		t.Fatalf("expected TLS and StrictHMAC enabled by default")
	}
	if cfg.RemoteAccessEnabled {
		t.Fatalf("expected RemoteAccessEnabled=false by default")
	}
	if cfg.UpdateChannel != "stable" {
		t.Fatalf("expected UpdateChannel=stable, got %q", cfg.UpdateChannel)
	}
	if cfg.RobloxMutexName != "ROBLOX_singletonEvent" {
		t.Fatalf("expected default RobloxMutexName, got %q", cfg.RobloxMutexName)
	}

	if err := store.Update(func(c *Config) {
		c.Port = 18888
		c.ClusterMode = "hub"
		c.ClusterNodeName = "Master-Test"
		c.UpdateChannel = "beta"
		c.RobloxWindowPrefixes = "Roblox,CustomClient"
	}); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	// Reload from disk into a fresh store
	store2 := NewStore(dir)
	got := store2.Get()
	if got.Port != 18888 || got.ClusterMode != "hub" || got.ClusterNodeName != "Master-Test" || got.UpdateChannel != "beta" {
		t.Fatalf("reloaded config mismatch: %+v", got)
	}
	if got.RobloxWindowPrefixes != "Roblox,CustomClient" {
		t.Fatalf("expected RobloxWindowPrefixes persisted, got %q", got.RobloxWindowPrefixes)
	}

	// Test Set()
	got.FpsCap = 30
	if err := store2.Set(got); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	store3 := NewStore(dir)
	if store3.Get().FpsCap != 30 {
		t.Fatalf("expected FpsCap=30 after Set, got %d", store3.Get().FpsCap)
	}
	if store3.path != filepath.Join(dir, "roscale64-config.json") {
		t.Fatalf("unexpected store path: %s", store3.path)
	}
}

func TestApplyPreset(t *testing.T) {
	cases := []struct {
		name      string
		wantOK    bool
		wantFps   int
		wantWin   string
		wantCpuOn bool
	}{
		{"balanced", true, 30, "mini", false},
		{"low_end", true, 15, "micro", true},
		{"super_kentang", true, 10, "ultra_micro", true},
		{"nonexistent", false, 15, "keep", false},
	}

	for _, tc := range cases {
		c := Default()
		c.RAMPassword = "keep-me"
		ok := ApplyPreset(&c, tc.name)
		if ok != tc.wantOK {
			t.Fatalf("ApplyPreset(%q) ok=%v, want %v", tc.name, ok, tc.wantOK)
		}
		if c.RAMPassword != "keep-me" {
			t.Fatalf("ApplyPreset(%q) clobbered RAMPassword", tc.name)
		}
		if ok {
			if c.FpsCap != tc.wantFps || c.WindowMode != tc.wantWin || c.CpuCapEnabled != tc.wantCpuOn {
				t.Fatalf("ApplyPreset(%q) got fps=%d win=%s cpuCap=%v", tc.name, c.FpsCap, c.WindowMode, c.CpuCapEnabled)
			}
		}
	}
}
