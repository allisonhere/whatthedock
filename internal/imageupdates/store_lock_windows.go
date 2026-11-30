package imageupdates

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockUpdateFile(file *os.File) error {
	var position windows.Overlapped
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &position)
}
