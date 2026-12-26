package telemetry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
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

func TestPollPresenceChunkedAuthenticatedAndOfflineReset(t *testing.T) {
	tmp := t.TempDir()
	store := config.NewStore(tmp)
	mgr := NewManager(store)

	var batchCalls atomic.Int32
	var forceOffline atomic.Bool

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != ".ROBLOSECURITY=SECRET_TEST_COOKIE" {
			t.Errorf("missing expected auth cookie header, got %q", r.Header.Get("Cookie"))
		}
		batchCalls.Add(1)
		var req struct {
			UserIDs []int64 `json:"userIds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("bad request body: %v", err)
		}
		if len(req.UserIDs) > 50 {
			t.Errorf("batch exceeded 50 userIDs: got %d", len(req.UserIDs))
		}
		type item struct {
			UserID           int64  `json:"userId"`
			UserPresenceType int    `json:"userPresenceType"`
			LastLocation     string `json:"lastLocation"`
			PlaceID          int64  `json:"placeId"`
			GameID           string `json:"gameId"`
		}
		resp := struct {
			UserPresences []item `json:"userPresences"`
		}{}
		for _, id := range req.UserIDs {
			if forceOffline.Load() {
				resp.UserPresences = append(resp.UserPresences, item{UserID: id, UserPresenceType: 0})
			} else if id == 1 {
				resp.UserPresences = append(resp.UserPresences, item{UserID: id, UserPresenceType: 2, LastLocation: "Blox Fruits", PlaceID: 2753915549, GameID: "job-123"})
			} else if id == 60 {
				resp.UserPresences = append(resp.UserPresences, item{UserID: id, UserPresenceType: 1, LastLocation: "Website"})
			} else {
				resp.UserPresences = append(resp.UserPresences, item{UserID: id, UserPresenceType: 0})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()
	mgr.presenceURL = ts.URL

	// 60 userIDs -> must be split into 2 batches (50 + 10)
	ids := make([]int64, 60)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	mgr.PollPresence(ids, "SECRET_TEST_COOKIE")
	if batchCalls.Load() != 2 {
		t.Fatalf("expected 2 chunked batch calls for 60 userIDs, got %d", batchCalls.Load())
	}
	t1 := mgr.Get("", 1, 0)
	if t1 == nil || t1.PresenceType != 2 || t1.LastLocation != "Blox Fruits" || t1.PlaceID != "2753915549" || t1.PresenceUpdatedAt == "" {
		t.Fatalf("unexpected presence for user 1: %+v", t1)
	}
	t60 := mgr.Get("", 60, 0)
	if t60 == nil || t60.PresenceType != 1 {
		t.Fatalf("unexpected presence for user 60: %+v", t60)
	}

	// Now user 1 goes offline -> LastLocation/PlaceID/ServerJobID must clear immediately!
	forceOffline.Store(true)
	mgr.PollPresence([]int64{1}, "SECRET_TEST_COOKIE")
	t1Off := mgr.Get("", 1, 0)
	if t1Off == nil || t1Off.PresenceType != 0 || t1Off.LastLocation != "" || t1Off.PlaceID != "" || t1Off.ServerJobID != "" {
		t.Fatalf("expected stale in-game metadata cleared on offline, got %+v", t1Off)
	}
}

func TestPresenceRateLimitCircuitBreaker(t *testing.T) {
	tmp := t.TempDir()
	store := config.NewStore(tmp)
	mgr := NewManager(store)

	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer ts.Close()
	mgr.presenceURL = ts.URL

	mgr.PollPresence([]int64{101}, "")
	rl := mgr.RateLimitStatus()
	if !rl.Limited || rl.Hits != 1 || rl.LastCode != 429 || rl.RemainingSec <= 0 {
		t.Fatalf("expected active rate-limit cooldown after 429, got %+v", rl)
	}
	// Subsequent call during cooldown must be skipped without hitting server
	mgr.PollPresence([]int64{101}, "")
	if hits.Load() != 1 {
		t.Fatalf("expected circuit breaker to skip second call during cooldown, got %d hits", hits.Load())
	}
}
