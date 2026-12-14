//go:build !unix

package files

import "io/fs"

// fileOwner has no numeric owner to report off Unix.
func fileOwner(fs.FileInfo) (uid, gid int, ok bool) { return -1, -1, false }
