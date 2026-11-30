//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package imageupdates

import (
	"errors"
	"os"
)

func lockUpdateFile(*os.File) error {
	return errors.New("file locking is unavailable on this platform")
}
