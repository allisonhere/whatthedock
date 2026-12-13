package ui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/actions"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
)

func TestNotificationSettingsRowsAndToggles(t *testing.T) {
	m := testModel()
	m.settingsDraft = m.settings
	var labels []string
	for _, row := range m.settingsRows() {
		labels = append(labels, row.label)
	}
	joined := strings.Join(labels, "|")
	for _, want := range []string{"Notifications", "ntfy topic URL", "Webhook URL", "Desktop notifications", "Notify on problems", "Send test notification", "Auto-update containers"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("settings rows lack %q: %s", want, joined)
		}
	}
	m.setSettingsTextFieldValue("Webhook URL", "  https://hooks.example/x  ")
	if m.settingsDraft.Notifications.WebhookURL != "https://hooks.example/x" || m.settingsTextFieldValue("Webhook URL") != "https://hooks.example/x" {
		t.Fatalf("webhook field = %q", m.settingsDraft.Notifications.WebhookURL)
	}
	for i, row := range m.settingsRows() {
		if row.label == "Notify on problems" {
			m.cycleSetting(i, 1)
		}
	}
	if !m.settingsDraft.Notifications.MuteProblems {
		t.Fatal("toggling Notify on problems did not mute problems")
	}
	if got := m.settings.persisted().Notifications; got != m.settings.Notifications {
		t.Fatalf("persisted notifications = %+v", got)
	}
}

func TestTestNotificationCmdUsesDraftSettings(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
	}))
	defer srv.Close()
	m := testModel()
	m.settingsDraft = m.settings
	m.settingsDraft.Notifications.WebhookURL = srv.URL
	msg := testNotificationCmd(m.settingsDraft.Notifications)().(notificationTestMsg)
	if msg.err != nil || !strings.Contains(body, "WhatTheDock test") {
		t.Fatalf("err = %v, body = %q", msg.err, body)
	}
	next, _ := m.Update(msg)
	if got := next.(Model); got.status != "test notification sent" || got.statusErr {
		t.Fatalf("status = %q (err %v)", got.status, got.statusErr)
	}
	if empty := testNotificationCmd(m.settings.Notifications)().(notificationTestMsg); empty.err == nil {
		t.Fatal("no channel configured should be an error")
	}
}

func TestAutoUpdateToggleFromKeysAndPalette(t *testing.T) {
	m := testModelWithSelectedContainer()
	selected := *m.selectedContainer()
	key := imageupdates.ContainerPolicyKey(selected)

	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("O")})
	got := next.(Model)
	if !containsField(got.settings.ImageUpdates.AutoUpdateContainers, key) || !got.autoUpdateEnabled(selected) {
		t.Fatalf("O did not enable auto-update: %q", got.settings.ImageUpdates.AutoUpdateContainers)
	}
	if got.settingsDraft.ImageUpdates.AutoUpdateContainers != got.settings.ImageUpdates.AutoUpdateContainers {
		t.Fatal("settings draft not kept in sync")
	}
	next, _ = got.executeCommand(actions.AutoUpdateContainer)
	if containsField(next.(Model).settings.ImageUpdates.AutoUpdateContainers, key) {
		t.Fatal("palette command did not turn auto-update back off")
	}

	got.overlay = overlayImageUpdates
	got.imageUpdates.results = map[domain.ResourceID]imageupdates.Result{selected.ID: {Container: selected.ID, State: imageupdates.Available}}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("O")})
	if containsField(next.(Model).settings.ImageUpdates.AutoUpdateContainers, key) {
		t.Fatal("O in Image Updates should toggle it off again")
	}
}

func TestAutoUpdateWarnsWhenContainerIsIgnored(t *testing.T) {
	m := testModelWithSelectedContainer()
	selected := *m.selectedContainer()
	m.settings.ImageUpdates.IgnoredContainers = imageupdates.ContainerPolicyKey(selected)
	m.toggleContainerAutoUpdate(selected)
	if !m.statusErr || !strings.Contains(m.status, "ignored") {
		t.Fatalf("status = %q, want an ignored warning", m.status)
	}
}

func TestToggleKeyList(t *testing.T) {
	list, on := toggleKeyList("a b", "c", []string{"c", "d"})
	if list != "a b c d" || !on {
		t.Fatalf("add: %q %v", list, on)
	}
	list, on = toggleKeyList(list, "c", []string{"c", "d"})
	if list != "a b" || on {
		t.Fatalf("remove: %q %v", list, on)
	}
}
