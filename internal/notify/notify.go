package notify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"roscale64/internal/config"
)

// Notifier dispatches rate-limited alert notifications to a Discord-compatible Webhook URL.
type Notifier struct {
	store *config.Store
	http  *http.Client

	mu       sync.Mutex
	lastSent map[string]time.Time
}

func New(store *config.Store) *Notifier {
	return &Notifier{
		store:    store,
		http:     &http.Client{Timeout: 8 * time.Second},
		lastSent: make(map[string]time.Time),
	}
}

// SendEvent sends a rate-limited notification for a deduplication key (cooldown: 5 minutes).
func (n *Notifier) SendEvent(eventKey, title, description string, color int) {
	cfg := n.store.Get()
	url := strings.TrimSpace(cfg.DiscordWebhookURL)
	if url == "" {
		return
	}
	n.mu.Lock()
	if last, ok := n.lastSent[eventKey]; ok && time.Since(last) < 5*time.Minute {
		n.mu.Unlock()
		return
	}
	n.lastSent[eventKey] = time.Now()
	n.mu.Unlock()

	go func() {
		_ = n.postWebhook(url, cfg.ClusterNodeName, title, description, color)
	}()
}

// SendTest sends an immediate test message synchronously and returns any HTTP error.
func (n *Notifier) SendTest(webhookURL string) error {
	url := strings.TrimSpace(webhookURL)
	if url == "" {
		url = strings.TrimSpace(n.store.Get().DiscordWebhookURL)
	}
	if url == "" {
		return fmt.Errorf("URL Discord Webhook belum diisi")
	}
	node := n.store.Get().ClusterNodeName
	return n.postWebhook(url, node, "HLMANAGER Webhook Terhubung", fmt.Sprintf("Notifikasi real-time dari node **%s** berhasil diuji!", node), 0x38bdf8)
}

func (n *Notifier) postWebhook(webhookURL, nodeName, title, desc string, color int) error {
	if nodeName == "" {
		nodeName = "HLMANAGER"
	}
	payload := map[string]any{
		"username": "HLMANAGER Alert",
		"embeds": []map[string]any{
			{
				"title":       title,
				"description": desc,
				"color":       color,
				"footer": map[string]string{
					"text": fmt.Sprintf("Node: %s • %s", nodeName, time.Now().Format("15:04:05")),
				},
			},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook merespons HTTP %d", resp.StatusCode)
	}
	return nil
}
