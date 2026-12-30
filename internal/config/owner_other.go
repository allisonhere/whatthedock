//go:build !unix

package config

import "io/fs"

// OwnedByCurrentUser is always true where files have no numeric owner.
func OwnedByCurrentUser(fs.FileInfo) bool { return true }
