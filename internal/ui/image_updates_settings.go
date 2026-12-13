package ui

import (
	"strconv"

	"github.com/allisonhere/whatthedock/internal/config"
)

func imageUpdateSettingsRows(s config.ImageUpdateSettings) []settingsRow {
	options := s.Options()
	return []settingsRow{
		{label: "Image Updates", kind: settingsRowSection},
		{label: "Automatic image checks", value: onOff(s.Automatic)},
		{label: "Check images on startup", value: onOff(s.Startup)},
		{label: "Image check interval", value: s.CheckInterval().String(), kind: settingsRowText},
		{label: "Registry timeout", value: options.Timeout.String(), kind: settingsRowText},
		{label: "Registry concurrency", value: strconv.Itoa(options.Concurrency), kind: settingsRowText},
		{label: "Registry cache", value: options.CacheLifetime.String(), kind: settingsRowText},
		{label: "Health timeout", value: s.VerificationTimeout().String(), kind: settingsRowText},
		{label: "Auto rollback", value: onOff(!s.DisableAutoRollback)},
		{label: "Rollback retention", value: s.RetentionPeriod().String(), kind: settingsRowText},
		{label: "Ignored images", value: emptyAs(s.IgnoredImages, "(none)"), kind: settingsRowText},
		{label: "Ignored containers", value: emptyAs(s.IgnoredContainers, "(none)"), kind: settingsRowText},
		{label: "Ignored digests", value: emptyAs(s.IgnoredDigests, "(none)"), kind: settingsRowText},
		{label: "Auto-update containers", value: emptyAs(s.AutoUpdateContainers, "(none)"), kind: settingsRowText},
	}
}

func imageUpdateSettingField(s *config.ImageUpdateSettings, label string) *string {
	switch label {
	case "Image check interval":
		return &s.Interval
	case "Registry timeout":
		return &s.RegistryTimeout
	case "Registry cache":
		return &s.CacheLifetime
	case "Health timeout":
		return &s.HealthTimeout
	case "Rollback retention":
		return &s.Retention
	case "Ignored images":
		return &s.IgnoredImages
	case "Ignored digests":
		return &s.IgnoredDigests
	case "Ignored containers":
		return &s.IgnoredContainers
	case "Auto-update containers":
		return &s.AutoUpdateContainers
	default:
		return nil
	}
}
