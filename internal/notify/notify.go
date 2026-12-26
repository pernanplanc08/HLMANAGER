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

// Notifier dispatches rate-limited alert notifications to Discord Webhook and/or Telegram Bot API.
type Notifier struct {
	store *config.Store
	http  *http.Client

	mu       sync.Mutex
	lastSent map[string]time.Time

	// Overridable Telegram API base URL for unit tests
	telegramBaseURL string
}

func New(store *config.Store) *Notifier {
	return &Notifier{
		store:           store,
		http:            &http.Client{Timeout: 8 * time.Second},
		lastSent:        make(map[string]time.Time),
		telegramBaseURL: "https://api.telegram.org",
	}
}

// SendEvent sends a rate-limited notification to configured Discord and/or Telegram targets (5m cooldown per eventKey).
func (n *Notifier) SendEvent(eventKey, title, description string, color int) {
	cfg := n.store.Get()
	discordURL := strings.TrimSpace(cfg.DiscordWebhookURL)
	tgToken := strings.TrimSpace(cfg.TelegramBotToken)
	tgChat := strings.TrimSpace(cfg.TelegramChatID)
	if discordURL == "" && (tgToken == "" || tgChat == "") {
		return
	}

	n.mu.Lock()
	if last, ok := n.lastSent[eventKey]; ok && time.Since(last) < 5*time.Minute {
		n.mu.Unlock()
		return
	}
	n.lastSent[eventKey] = time.Now()
	n.mu.Unlock()

	node := cfg.ClusterNodeName
	go func() {
		if discordURL != "" {
			_ = n.postDiscord(discordURL, node, title, description, color)
		}
		if tgToken != "" && tgChat != "" {
			_ = n.postTelegram(tgToken, tgChat, node, title, description)
		}
	}()
}

// SendTest sends an immediate test message to any configured Discord Webhook and/or Telegram Bot.
func (n *Notifier) SendTest(discordURL, tgToken, tgChat string) error {
	cfg := n.store.Get()
	if strings.TrimSpace(discordURL) == "" {
		discordURL = strings.TrimSpace(cfg.DiscordWebhookURL)
	}
	if strings.TrimSpace(tgToken) == "" {
		tgToken = strings.TrimSpace(cfg.TelegramBotToken)
	}
	if strings.TrimSpace(tgChat) == "" {
		tgChat = strings.TrimSpace(cfg.TelegramChatID)
	}
	if discordURL == "" && (tgToken == "" || tgChat == "") {
		return fmt.Errorf("isi minimal Discord Webhook URL atau Telegram Bot Token + Chat ID")
	}

	node := cfg.ClusterNodeName
	title := "HLMANAGER v2.8 Alert Terhubung"
	desc := fmt.Sprintf("Notifikasi real-time dari node **%s** berhasil diuji!", node)

	var errs []string
	if discordURL != "" {
		if err := n.postDiscord(discordURL, node, title, desc, 0x38bdf8); err != nil {
			errs = append(errs, "Discord: "+err.Error())
		}
	}
	if tgToken != "" && tgChat != "" {
		if err := n.postTelegram(tgToken, tgChat, node, title, strings.ReplaceAll(desc, "**", "")); err != nil {
			errs = append(errs, "Telegram: "+err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, " | "))
	}
	return nil
}

func (n *Notifier) postDiscord(webhookURL, nodeName, title, desc string, color int) error {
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
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func (n *Notifier) postTelegram(botToken, chatID, nodeName, title, desc string) error {
	if nodeName == "" {
		nodeName = "HLMANAGER"
	}
	cleanDesc := strings.ReplaceAll(desc, "**", "")
	text := fmt.Sprintf("[%s] %s\n%s\nWaktu: %s", nodeName, title, cleanDesc, time.Now().Format("15:04:05"))
	payload := map[string]string{
		"chat_id": chatID,
		"text":    text,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(n.telegramBaseURL, "/"), botToken)
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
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
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
