package lock

import "golang.org/x/sys/unix"

// processName is a process's name, of which macOS keeps the first 16 bytes.
func processName(pid int) (string, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", false
	}
	return unix.ByteSliceToString(info.Proc.P_comm[:]), true
}
