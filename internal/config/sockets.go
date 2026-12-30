package config

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxSocketPath is the longest unix socket path that works everywhere:
// macOS allows 104 bytes and Linux 108, both including the trailing NUL.
const maxSocketPath = 103

// tunnelSocketNameLen is the length of a defaultLocalSocket file name.
const tunnelSocketNameLen = 2*10 + len(".sock")

// TunnelSocketDir is the per-user directory default tunnel sockets live in:
// the user's runtime directory, else their cache. A path too long for a unix
// socket falls back to a per-user directory in /tmp. The directory may not
// exist yet; whoever binds a socket there creates it 0700.
func TunnelSocketDir() string {
	var candidates []string
	if dir := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(dir) {
		// sudo -E and su can leave another user's runtime directory here.
		if info, err := os.Stat(dir); err == nil && info.IsDir() && OwnedByCurrentUser(info) {
			candidates = append(candidates, dir)
		}
	}
	if dir, err := os.UserCacheDir(); err == nil {
		candidates = append(candidates, dir)
	}
	for _, base := range candidates {
		dir := filepath.Join(base, "whatthedock", "tunnels")
		if len(dir)+1+tunnelSocketNameLen <= maxSocketPath {
			return dir
		}
	}
	return fmt.Sprintf("/tmp/whatthedock-%d", os.Getuid())
}

// defaultLocalSocket names a system's tunnel socket after everything that
// decides where the tunnel leads. A forward outlives the app and even its
// system's entry, so a socket named after the ID alone would hand a new
// system with a recycled ID the old system's host.
func defaultLocalSocket(system System) string {
	fields := []string{system.ID, system.SSHUser, system.SSHHost, system.SSHPort, system.RemoteSocket}
	hash := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return filepath.Join(TunnelSocketDir(), fmt.Sprintf("%x.sock", hash[:10]))
}
