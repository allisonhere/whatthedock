package update

import (
	"path/filepath"
	"strings"
)

// UpdatesManagedExternally is set at build time for packaged builds whose
// updates belong to a package manager. Its value is the command users run
// to update, for example:
//
//	-X github.com/allisonhere/whatthedock/internal/update.UpdatesManagedExternally='sudo apt upgrade whatthedock'
//
// An empty value leaves updates to the in-app GitHub updater, unless the
// binary's location shows a package manager installed it (see
// ManagedUpdateCommand).
var UpdatesManagedExternally = ""

// ManagedUpdateCommand returns the command that updates this build when a
// package manager owns it, or "" when the in-app updater should run. The
// AUR -bin package and the Homebrew formula ship the official release
// binary, which has no build-time value, so their install locations are
// recognised too. Replacing a package-managed binary would fail without
// root, or desync the package database.
func ManagedUpdateCommand() string {
	if UpdatesManagedExternally != "" {
		return UpdatesManagedExternally
	}
	exe, err := executableOverride()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return managedCommandForPath(exe)
}

func managedCommandForPath(exe string) string {
	exe = filepath.ToSlash(exe)
	switch {
	case strings.Contains(exe, "/Cellar/whatthedock/"):
		return "brew upgrade whatthedock"
	case strings.HasPrefix(exe, "/usr/bin/"), strings.HasPrefix(exe, "/usr/sbin/"), strings.HasPrefix(exe, "/bin/"):
		return "yay -Syu whatthedock-bin (or your package manager)"
	default:
		return ""
	}
}
