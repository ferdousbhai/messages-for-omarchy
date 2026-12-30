package out

import (
	"errors"
	"testing"
)

func TestServiceCommandsAreThisSystems(t *testing.T) {
	defer func(was string) { goos = was }(goos)
	const said = "stop it (systemctl --user stop\ntgcli-sync), then systemctl --user start tgcli-sync"
	goos = "linux"
	if got := Native(said); got != said {
		t.Errorf("linux: %q", got)
	}
	goos = "darwin"
	want := "stop it (launchctl bootout gui/$(id -u)/com.ferdousbhai.tgcli-sync), then launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.ferdousbhai.tgcli-sync.plist"
	if got := Native(said); got != want {
		t.Errorf("mac: %q", got)
	}
	if got := Native("systemctl --user restart wacli-sync"); got != "launchctl kickstart -k gui/$(id -u)/com.ferdousbhai.wacli-sync" {
		t.Errorf("mac: %q", got)
	}
}

func TestLaunchdDoesNotRestartWhatARestartWontHelp(t *testing.T) {
	defer func(was string) { goos = was }(goos)
	goos = "darwin"
	unlinked, other := NotLinked(errors.New("unlinked"), ""), errors.New("no network")
	t.Setenv("XPC_SERVICE_NAME", "com.ferdousbhai.wacli-sync")
	if ExitStatus(unlinked) != 0 || ExitStatus(other) == 0 {
		t.Errorf("as a service: %d %d", ExitStatus(unlinked), ExitStatus(other))
	}
	t.Setenv("XPC_SERVICE_NAME", "0")
	if ExitStatus(unlinked) != ExitNotLinked {
		t.Errorf("in a terminal: %d", ExitStatus(unlinked))
	}
}
