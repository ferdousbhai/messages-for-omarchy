package out

import (
	"os"
	"regexp"
	"runtime"
	"strings"
)

// ServicePrefix begins the name of a tool's sync service on a Mac: launchd's
// com.ferdousbhai.wacli-sync is systemd's wacli-sync.
const ServicePrefix = "com.ferdousbhai."

var goos = runtime.GOOS // a test's otherwise

var systemctlRE = regexp.MustCompile(`systemctl --user\s+(enable --now|start|stop|restart)\s+([a-z]+-sync)`)

// Native is a text for people or agents with the commands of this system in
// it: they are written for systemd, and launchd's take their place on a Mac.
func Native(s string) string {
	if goos != "darwin" {
		return s
	}
	return systemctlRE.ReplaceAllStringFunc(s, func(command string) string {
		m := systemctlRE.FindStringSubmatch(command)
		name := ServicePrefix + m[2]
		switch m[1] {
		case "stop":
			return "launchctl bootout gui/$(id -u)/" + name
		case "restart":
			return "launchctl kickstart -k gui/$(id -u)/" + name
		}
		return "launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/" + name + ".plist"
	})
}

// ExitStatus is what a tool that failed with err ends with. systemd is told
// which statuses a restart won't help (RestartPreventExitStatus); launchd
// can only be told that a success is not started again.
func ExitStatus(err error) int {
	code := ExitCode(err)
	if goos == "darwin" && strings.HasPrefix(os.Getenv("XPC_SERVICE_NAME"), ServicePrefix) && (code == ExitNotLinked || code == ExitHalted) {
		return 0
	}
	return code
}
