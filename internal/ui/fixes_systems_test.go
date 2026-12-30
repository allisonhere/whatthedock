package ui

import (
	"testing"

	"github.com/allisonhere/whatthedock/internal/config"
)

// After deleting remote-2 from [local, remote-2, remote-3], len(systems)+1 is
// 3 — remote-3 again, with the same tunnel socket and keychain entry.
func TestAddSystemPicksAnIDNoSystemUses(t *testing.T) {
	model := testModel()
	model.systems = []config.System{
		{ID: "local", Name: "local", Kind: "local"},
		{ID: "remote-3", Name: "nope", Kind: "ssh", SSHHost: "nope"},
	}
	model.startAddSystem()
	if model.systemDraft.ID != "remote-1" {
		t.Fatalf("new system ID = %q, want the free remote-1", model.systemDraft.ID)
	}

	model.systems = append(model.systems, config.System{ID: "remote-1", Name: "a", Kind: "ssh", SSHHost: "a"})
	model.startAddSystem()
	if model.systemDraft.ID != "remote-2" {
		t.Fatalf("new system ID = %q, want remote-2 (remote-1 and remote-3 are taken)", model.systemDraft.ID)
	}
}

// addSystem saves a new SSH system for host through the form's own handlers.
func addSystem(t *testing.T, model *Model, host string) config.System {
	t.Helper()
	model.startAddSystem()
	model.systemDraft.SSHHost = host
	model.saveSystemDraft()
	if model.statusErr {
		t.Fatalf("saving %s failed: %s", host, model.status)
	}
	return model.systems[model.systemsCursor]
}

// A deleted system's tunnel keeps running. The next system gets its number
// back, and used to get its socket too — sending Docker actions to the old
// host.
func TestAddSystemNeverGetsADeletedSystemsSocket(t *testing.T) {
	model := testModel()
	first := addSystem(t, &model, "old-host")
	model.deleteCurrentSystem()
	second := addSystem(t, &model, "new-host")
	if second.ID != first.ID {
		t.Fatalf("second system ID = %q, want the recycled %q", second.ID, first.ID)
	}
	if second.LocalSocket == "" || second.LocalSocket == first.LocalSocket {
		t.Fatalf("new system socket = %q, old system's = %q, want a different one", second.LocalSocket, first.LocalSocket)
	}

	// Two live systems never share one either.
	if third := addSystem(t, &model, "new-host"); third.LocalSocket == second.LocalSocket {
		t.Fatalf("systems %q and %q share socket %q", second.ID, third.ID, third.LocalSocket)
	}
}

// A rejected save must not pin a socket chosen for the rejected endpoint.
func TestRejectedDraftDoesNotFixTheSocket(t *testing.T) {
	model := testModel()
	model.startAddSystem()
	model.saveSystemDraft() // no host yet
	if !model.statusErr || model.systemDraft.LocalSocket != "" {
		t.Fatalf("err = %v, socket = %q, want a rejected draft with no socket", model.statusErr, model.systemDraft.LocalSocket)
	}
}

// Editing the host, directly or by way of a local system, moves off the
// socket whose tunnel still leads to the previous host.
func TestEditingASystemsEndpointChangesItsSocket(t *testing.T) {
	model := testModel()
	before := addSystem(t, &model, "old-host")

	model.startEditSystem()
	model.systemDraft.SSHHost = "new-host"
	model.saveSystemDraft()
	edited := model.systems[model.systemsCursor]
	if edited.LocalSocket == before.LocalSocket {
		t.Fatalf("edited system kept socket %q", before.LocalSocket)
	}

	model.startEditSystem()
	model.toggleSystemKind()
	model.saveSystemDraft()
	model.startEditSystem()
	model.toggleSystemKind()
	model.systemDraft.SSHHost = "third-host"
	model.saveSystemDraft()
	if got := model.systems[model.systemsCursor].LocalSocket; got == edited.LocalSocket {
		t.Fatalf("system kept socket %q after a detour through local", got)
	}
}

// A new system whose ID exists must not save, and must not touch the other
// system's keychain entry.
func TestSaveNewSystemRejectsDuplicateIDWithoutStoringPassword(t *testing.T) {
	model := testModel()
	store := stubPasswordStore(&model)
	store["remote-1"] = "original"
	model.systems = append(model.systems, config.System{ID: "remote-1", Name: "a", Kind: "ssh", SSHHost: "a", SSHAuth: "keychain"})
	model.systemDraft = config.System{ID: "remote-1", Name: "b", Kind: "ssh", SSHHost: "b", SSHAuth: "keychain"}
	model.systemDraftNew = true
	model.systemDraftPassword = "intruder"

	model.saveSystemDraft()

	if !model.statusErr || store["remote-1"] != "original" || len(model.systems) != 2 {
		t.Fatalf("err=%v store=%v systems=%d; a duplicate ID must be rejected before the keychain is written", model.statusErr, store, len(model.systems))
	}
}

func TestSwitchingAwayFromKeychainForgetsTheStoredPassword(t *testing.T) {
	model := testModel()
	store := stubPasswordStore(&model)
	store["remote-1"] = "secret"
	model.systems = append(model.systems, config.System{ID: "remote-1", Name: "a", Kind: "ssh", SSHHost: "a", SSHUser: "u", SSHAuth: "keychain"})
	model.systemsCursor = 1
	model.systemDraft = config.System{ID: "remote-1", Name: "a", Kind: "ssh", SSHHost: "a", SSHUser: "u", SSHAuth: "config"}

	model.saveSystemDraft()

	if _, still := store["remote-1"]; still {
		t.Fatalf("password for remote-1 survived a switch to config auth: %v", store)
	}
}

func TestDeletingASystemForgetsItsPasswordWhateverItsCurrentAuth(t *testing.T) {
	model := testModel()
	store := stubPasswordStore(&model)
	store["remote-1"] = "stale"
	model.systems = append(model.systems, config.System{ID: "remote-1", Name: "a", Kind: "ssh", SSHHost: "a", SSHAuth: "config"})
	model.systemsCursor = 1

	model.deleteCurrentSystem()

	if _, still := store["remote-1"]; still || len(model.systems) != 1 {
		t.Fatalf("store=%v systems=%d; delete should drop the system and any leftover secret", store, len(model.systems))
	}
}
