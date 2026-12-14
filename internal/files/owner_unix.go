//go:build unix

package files

import (
	"io/fs"
	"syscall"
)

// fileOwner reads a local file's numeric owner.
func fileOwner(info fs.FileInfo) (uid, gid int, ok bool) {
	if st, isStat := info.Sys().(*syscall.Stat_t); isStat {
		return int(st.Uid), int(st.Gid), true
	}
	return -1, -1, false
}
