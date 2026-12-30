//go:build unix

package config

import (
	"io/fs"
	"os"
	"syscall"
)

// OwnedByCurrentUser reports whether info's file belongs to the user running
// whatthedock.
func OwnedByCurrentUser(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
