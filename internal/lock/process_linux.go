package lock

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func processName(pid int) (string, bool) {
	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return "", false
	}
	exe, _, _ := strings.Cut(string(cmdline), "\x00")
	return filepath.Base(exe), true
}
