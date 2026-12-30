package lock

import (
	"os"

	"golang.org/x/sys/unix"
)

// processName is a process's name, of which macOS keeps the first 16 bytes.
func processName(pid int) (string, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", false
	}
	return unix.ByteSliceToString(info.Proc.P_comm[:]), true
}

// lockHeld reports whether someone holds the flock on path. macOS keeps both
// kinds of lock in one list, so asking which fcntl lock would be in the way
// tells of a flock too, without touching it.
func lockHeld(path string) (held, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer f.Close()
	l := unix.Flock_t{Type: unix.F_WRLCK}
	if err := unix.FcntlFlock(f.Fd(), unix.F_GETLK, &l); err != nil {
		return false, false
	}
	return l.Type != unix.F_UNLCK, true
}
