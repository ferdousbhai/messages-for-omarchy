package iphone

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// errNoCable: libimobiledevice speaks to an iPhone on a cable.
var errNoCable = errors.New("a backup over the cable needs the package libimobiledevice (sudo pacman -S libimobiledevice)")

// BackUp makes a backup of the iPhone on the cable into dir and answers its
// folder. say tells the user what the phone wants of them, progress is
// where the backup's own lines go.
func BackUp(ctx context.Context, dir string, say func(string), progress io.Writer) (string, error) {
	if _, err := exec.LookPath("idevicebackup2"); err != nil {
		return "", errNoCable
	}
	out, err := exec.CommandContext(ctx, "idevice_id", "-l").Output()
	if err != nil {
		return "", fmt.Errorf("looking for an iPhone on the cable: %w", err)
	}
	var udid string
	switch phones := strings.Fields(string(out)); len(phones) {
	case 0:
		return "", errors.New("no iPhone on the cable: plug it in and unlock it")
	case 1:
		udid = phones[0]
	default:
		return "", errors.New("several iPhones are plugged in: leave one")
	}
	if strings.Trim(strings.ToLower(udid), "0123456789abcdef-") != "" {
		return "", errors.New("the iPhone gives an odd name for itself")
	}
	for told := false; ; {
		if exec.CommandContext(ctx, "idevicepair", "-u", udid, "validate").Run() == nil {
			break
		}
		why, err := exec.CommandContext(ctx, "idevicepair", "-u", udid, "pair").CombinedOutput()
		if err == nil {
			break
		}
		if !told {
			told = true
			say("On the iPhone: unlock it, tap Trust and enter its passcode.")
		}
		if bytes.Contains(why, []byte("denied")) {
			return "", errors.New("the iPhone was told not to trust this computer; plug it in again and tap Trust")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	say("Backing up the iPhone. It asks for its passcode; keep it plugged in. This takes as long as the phone is full.")
	cmd := exec.CommandContext(ctx, "idevicebackup2", "-u", udid, "backup", dir)
	cmd.Stdout, cmd.Stderr = progress, progress
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("the backup did not finish: %w", err)
	}
	return FindBackup(filepath.Join(dir, udid))
}
