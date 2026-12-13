package config

import "github.com/allisonhere/whatthedock/internal/notify"

// NotificationSettings configures alerts sent by `whatthedock watch` (and
// the Settings "Send test notification" action). Every event kind is on by
// default once any channel is set; the Mute* flags turn one off.
type NotificationSettings struct {
	NtfyURL         string `json:"ntfyUrl,omitempty"`
	NtfyToken       string `json:"ntfyToken,omitempty"`
	WebhookURL      string `json:"webhookUrl,omitempty"`
	Desktop         bool   `json:"desktop,omitempty"`
	MuteProblems    bool   `json:"muteProblems,omitempty"`
	MuteUpdates     bool   `json:"muteUpdates,omitempty"`
	MuteAutoUpdates bool   `json:"muteAutoUpdates,omitempty"`
}

func (s NotificationSettings) NotifyConfig() notify.Config {
	return notify.Config{NtfyURL: s.NtfyURL, NtfyToken: s.NtfyToken, WebhookURL: s.WebhookURL, Desktop: s.Desktop}
}

// Configured reports whether any channel is set.
func (s NotificationSettings) Configured() bool {
	return s.NtfyURL != "" || s.WebhookURL != "" || s.Desktop
}
