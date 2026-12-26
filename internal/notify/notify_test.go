package notify

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"roscale64/internal/config"
)

func TestDiscordAndTelegramAlerts(t *testing.T) {
	var discordHits, tgHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/discord") {
			discordHits.Add(1)
			w.WriteHeader(204)
			return
		}
		if strings.Contains(r.URL.Path, "/sendMessage") {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["chat_id"] != "123456" {
				t.Errorf("unexpected telegram chat_id: %v", body)
			}
			tgHits.Add(1)
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()

	store := config.NewStore(t.TempDir())
	_ = store.Update(func(c *config.Config) {
		c.ClusterNodeName = "VPS-Test"
		c.DiscordWebhookURL = srv.URL + "/discord"
		c.TelegramBotToken = "TESTTOKEN"
		c.TelegramChatID = "123456"
	})
	n := New(store)
	n.telegramBaseURL = srv.URL

	if err := n.SendTest("", "", ""); err != nil {
		t.Fatalf("SendTest failed: %v", err)
	}
	if discordHits.Load() != 1 || tgHits.Load() != 1 {
		t.Fatalf("expected 1 discord & 1 telegram hit, got discord=%d tg=%d", discordHits.Load(), tgHits.Load())
	}
}
