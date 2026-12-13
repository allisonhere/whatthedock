package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
)

// containerIgnoreKeys returns the ignored-containers policy keys that
// toggling target should flip. Compose replicas share one service image, so
// ignoring one replica ignores the whole service rather than leaving the
// update indicator on its siblings.
func containerIgnoreKeys(target domain.Container, all []domain.Container) []string {
	if target.Compose.Project == "" {
		return []string{imageupdates.ContainerPolicyKey(target)}
	}
	var keys []string
	for _, ctr := range all {
		if ctr.ID.Host == target.ID.Host && ctr.Compose.Project == target.Compose.Project && ctr.Compose.Service == target.Compose.Service {
			keys = append(keys, imageupdates.ContainerPolicyKey(ctr))
		}
	}
	return keys
}

// toggleContainerImageIgnore adds target (and its Compose replicas) to the
// ignored-containers setting, or removes them if target is already ignored.
// Ignoring takes effect immediately without a registry round trip;
// unignoring re-checks the affected containers.
func (m *Model) toggleContainerImageIgnore(target domain.Container) tea.Cmd {
	policy := &m.settings.ImageUpdates
	all := m.snapshotContainers()
	keys := containerIgnoreKeys(target, all)
	var ignoring bool
	policy.IgnoredContainers, ignoring = toggleKeyList(policy.IgnoredContainers, imageupdates.ContainerPolicyKey(target), keys)
	m.settingsDraft.ImageUpdates.IgnoredContainers = policy.IgnoredContainers
	m.saveSettings()

	affected := make(map[string]bool, len(keys))
	for _, key := range keys {
		affected[key] = true
	}
	var members []domain.Container
	for _, ctr := range all {
		if affected[imageupdates.ContainerPolicyKey(ctr)] {
			members = append(members, ctr)
		}
	}
	if !affected[imageupdates.ContainerPolicyKey(target)] {
		members = append(members, target)
	}
	name := target.DisplayName()
	if target.Compose.Project != "" {
		name = target.Compose.Project + "/" + target.Compose.Service
	}
	if !ignoring {
		for _, ctr := range members {
			delete(m.imageUpdates.results, ctr.ID)
		}
		m.status, m.statusErr = "image updates no longer ignored for "+name, false
		return m.checkImageUpdates(members, false)
	}
	if m.imageUpdates.results == nil {
		m.imageUpdates.results = make(map[domain.ResourceID]imageupdates.Result)
	}
	for _, ctr := range members {
		result := m.imageUpdates.results[ctr.ID]
		result.Container = ctr.ID
		if result.OriginalReference == "" {
			result.OriginalReference = ctr.Image
		}
		result.State, result.Ignore = imageupdates.Ignored, "Container"
		m.imageUpdates.results[ctr.ID] = result
		delete(m.imageUpdates.chosen, ctr.ID)
	}
	m.status, m.statusErr = "image updates ignored for "+name+" (I again to undo)", false
	return nil
}

// toggleKeyList flips keys in a space-separated list. They are all added
// when primary is absent and all removed when it is present; on reports
// the new state. Existing order is kept.
func toggleKeyList(list, primary string, keys []string) (string, bool) {
	existing := strings.Fields(list)
	set := make(map[string]bool, len(existing))
	for _, key := range existing {
		set[key] = true
	}
	on := !set[primary]
	for _, key := range keys {
		if on && !set[key] {
			existing = append(existing, key)
		}
		set[key] = on
	}
	kept := existing[:0]
	for _, key := range existing {
		if set[key] {
			kept = append(kept, key)
		}
	}
	return strings.Join(kept, " "), on
}
