package ui

import (
	"strings"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
)

// toggleContainerAutoUpdate adds target (and its Compose replicas) to the
// auto-update list that `whatthedock watch` deploys from, or removes them.
func (m *Model) toggleContainerAutoUpdate(target domain.Container) {
	policy := &m.settings.ImageUpdates
	key := imageupdates.ContainerPolicyKey(target)
	var on bool
	policy.AutoUpdateContainers, on = toggleKeyList(policy.AutoUpdateContainers, key, containerIgnoreKeys(target, m.snapshotContainers()))
	m.settingsDraft.ImageUpdates.AutoUpdateContainers = policy.AutoUpdateContainers
	m.saveSettings()
	name := target.DisplayName()
	if target.Compose.Project != "" {
		name = target.Compose.Project + "/" + target.Compose.Service
	}
	switch {
	case !on:
		m.status, m.statusErr = "automatic updates off for "+name, false
	case containsField(policy.IgnoredContainers, key):
		m.status, m.statusErr = "automatic updates on for "+name+", but its updates are ignored (I to unignore)", true
	default:
		m.status, m.statusErr = "automatic updates on for "+name+"; whatthedock watch deploys them (O again to undo)", false
	}
}

func (m Model) autoUpdateEnabled(ctr domain.Container) bool {
	return containsField(m.settings.ImageUpdates.AutoUpdateContainers, imageupdates.ContainerPolicyKey(ctr))
}

func containsField(list, value string) bool {
	for _, field := range strings.Fields(list) {
		if field == value {
			return true
		}
	}
	return false
}
