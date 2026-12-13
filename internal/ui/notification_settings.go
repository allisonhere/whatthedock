package ui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/notify"
)

func notificationSettingsRows(s config.NotificationSettings) []settingsRow {
	return []settingsRow{
		{label: "Notifications", kind: settingsRowSection},
		{label: "ntfy topic URL", value: emptyAs(short(s.NtfyURL, 30), "(off)"), kind: settingsRowText},
		{label: "ntfy token", value: maskedSecret(s.NtfyToken), kind: settingsRowSecretText},
		{label: "Webhook URL", value: emptyAs(short(s.WebhookURL, 30), "(off)"), kind: settingsRowText},
		{label: "Desktop notifications", value: onOff(s.Desktop)},
		{label: "Notify on problems", value: onOff(!s.MuteProblems)},
		{label: "Notify on updates", value: onOff(!s.MuteUpdates)},
		{label: "Notify on auto-updates", value: onOff(!s.MuteAutoUpdates)},
		{label: "Send test notification", value: "send", kind: settingsRowAction, action: settingsActionTestNotification},
	}
}

func notificationSettingField(s *config.NotificationSettings, label string) *string {
	switch label {
	case "ntfy topic URL":
		return &s.NtfyURL
	case "ntfy token":
		return &s.NtfyToken
	case "Webhook URL":
		return &s.WebhookURL
	default:
		return nil
	}
}

// toggleNotificationSetting flips a boolean Notifications row; it reports
// whether label was one of them.
func toggleNotificationSetting(s *config.NotificationSettings, label string) bool {
	switch label {
	case "Desktop notifications":
		s.Desktop = !s.Desktop
	case "Notify on problems":
		s.MuteProblems = !s.MuteProblems
	case "Notify on updates":
		s.MuteUpdates = !s.MuteUpdates
	case "Notify on auto-updates":
		s.MuteAutoUpdates = !s.MuteAutoUpdates
	default:
		return false
	}
	return true
}

func notificationSettingHint(label string) (string, bool) {
	switch label {
	case "ntfy topic URL":
		return "full topic URL, such as https://ntfy.sh/my-private-topic; alerts come from `whatthedock watch`", true
	case "ntfy token":
		return "optional access token for a protected ntfy topic", true
	case "Webhook URL":
		return "receives a JSON POST; works with Gotify, Discord, Slack, and Mattermost webhooks", true
	case "Desktop notifications":
		return "show alerts with notify-send on the machine running watch", true
	case "Notify on problems":
		return "a container died, became unhealthy, or is restart-looping", true
	case "Notify on updates":
		return "new image updates were found (once per new version)", true
	case "Notify on auto-updates":
		return "an automatic update succeeded, failed, or was rolled back", true
	case "Send test notification":
		return "send a test alert using the values above, saved or not", true
	}
	return "", false
}

type notificationTestMsg struct{ err error }

// testNotificationCmd sends a test alert with the draft settings, so a URL
// can be checked before it is saved.
func testNotificationCmd(s config.NotificationSettings) tea.Cmd {
	return func() tea.Msg {
		sender, err := notify.New(s.NotifyConfig())
		if err != nil {
			return notificationTestMsg{err}
		}
		if !sender.Enabled() {
			return notificationTestMsg{errNoNotificationChannel}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return notificationTestMsg{sender.Send(ctx, notify.Message{Title: "WhatTheDock test", Body: "Notifications are working.", Kind: "test", Tags: []string{"whale"}})}
	}
}

type notificationError string

func (e notificationError) Error() string { return string(e) }

const errNoNotificationChannel = notificationError("set an ntfy URL, a webhook URL, or desktop notifications first")
