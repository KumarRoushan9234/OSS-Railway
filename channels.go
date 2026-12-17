package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Alert channels beyond email and the generic webhook: Telegram, Slack and Discord,
// and per-service rules for which alerts are sent at all.

var telegramAPI = "https://api.telegram.org" // a test points this at a fake server

// Per-service alert rules (services.notify). Alerts are always listed in the dashboard;
// the rule only decides whether they are sent.
const (
	notifyAll      = ""
	notifyFailures = "failures"
	notifyOff      = "off"
)

// failureKinds need a person: something is down or lost. A single crash that restarted is not one.
var failureKinds = map[string]bool{
	"crash_loop": true, "oom": true, "unhealthy": true, "down": true,
	"deploy_failed": true, "approval": true, "backup_failed": true, "cron_failed": true,
}

func validNotifyRule(r string) bool {
	return r == notifyAll || r == notifyFailures || r == notifyOff
}

// shouldSend applies a service's rule to an alert kind. Server-wide alerts (no service) always go out.
func (a *App) shouldSend(kind string, serviceID int64) bool {
	if serviceID == 0 {
		return true
	}
	var rule string
	a.db.QueryRow(`SELECT notify FROM services WHERE id = ?`, serviceID).Scan(&rule)
	switch rule {
	case notifyOff:
		return false
	case notifyFailures:
		return failureKinds[kind] || kind == "up" // the all-clear for a "down" that was sent
	}
	return true
}

var (
	telegramTokenRe = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{30,60}$`)
	telegramChatRe  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{5,32})$`)
)

// validSlackWebhook and validDiscordWebhook only allow the services' own hosts,
// so a pasted URL can never make the panel post to an address on the server's network.
func validSlackWebhook(u string) bool {
	p, err := url.Parse(u)
	return err == nil && p.Scheme == "https" && p.Host == "hooks.slack.com" && strings.HasPrefix(p.Path, "/services/") && p.User == nil
}

func validDiscordWebhook(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" || p.User != nil || !strings.HasPrefix(p.Path, "/api/webhooks/") {
		return false
	}
	switch p.Host {
	case "discord.com", "discordapp.com", "ptb.discord.com", "canary.discord.com":
		return true
	}
	return false
}

// channelResult is one channel's outcome; Err is "" when it was sent.
type channelResult struct {
	Channel string `json:"channel"`
	Err     string `json:"error,omitempty"`
}

// sendAll sends to every configured channel and reports each one. Unconfigured channels are skipped.
func (a *App) sendAll(subject, body string) []channelResult {
	var out []channelResult
	try := func(name string, configured bool, send func() error) {
		if !configured {
			return
		}
		r := channelResult{Channel: name}
		if err := send(); err != nil {
			r.Err = firstLine(err.Error())
		}
		out = append(out, r)
	}
	try("email", a.setting("smtp_host") != "" && a.setting("alert_to") != "", func() error { return a.sendEmail(subject, body) })
	try("webhook", a.setting("webhook_url") != "", func() error { return a.sendWebhook(subject) })
	try("telegram", a.setting("telegram_token") != "" && a.setting("telegram_chat") != "", func() error { return a.sendTelegram(subject) })
	try("slack", a.setting("slack_webhook") != "", func() error {
		return postJSON(a.secretSetting("slack_webhook"), map[string]string{"text": subject}, "Slack")
	})
	try("discord", a.setting("discord_webhook") != "", func() error {
		return postJSON(a.secretSetting("discord_webhook"), map[string]string{"content": subject}, "Discord")
	})
	return out
}

func (a *App) sendTelegram(text string) error {
	token, chat := a.secretSetting("telegram_token"), a.setting("telegram_chat")
	return postJSON(telegramAPI+"/bot"+token+"/sendMessage",
		map[string]any{"chat_id": chat, "text": text, "disable_web_page_preview": true}, "Telegram")
}

var channelClient = &http.Client{Timeout: 10 * time.Second}

// postJSON posts v to target and turns a refusal into a short error. The URL is never part of an
// error: webhook URLs and the Telegram bot token are secrets and errors end up in logs.
func postJSON(target string, v any, service string) error {
	b, _ := json.Marshal(v)
	resp, err := channelClient.Post(target, "application/json", bytes.NewReader(b))
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("could not reach %s: %v", service, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	var e struct {
		Description string `json:"description"` // Telegram
		Message     string `json:"message"`     // Discord
	}
	json.Unmarshal(raw, &e)
	reason := e.Description + e.Message
	if reason == "" {
		reason = strings.TrimSpace(string(raw)) // Slack answers in plain text, e.g. "invalid_token"
	}
	if reason == "" || len(reason) > 200 {
		reason = resp.Status
	}
	return fmt.Errorf("%s refused the message: %s", service, reason)
}
