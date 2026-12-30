package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/config"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// takeOver moves what smscli, gmsgcli's name in 0.40.0, kept where it kept
// it by default: the pairings, the chats and the agent skill. The pairings go
// last, so one that was stopped is finished by the next run.
func takeOver() error {
	store := config.StateDir("", "smscli")
	if tool.Current != tool.GoogleMessages || os.Getenv(tool.Env("STORE_DIR")) != "" || os.Getenv(tool.Env("DIR")) != "" || !there(filepath.Join(store, "accounts.json")) {
		return nil
	}
	newStore, dir := config.StateDir("", tool.Current.Name), defaultDir()
	if there(newStore) {
		return nil // paired anew under this name
	}
	l, err := lock.Acquire(store)
	for end := time.Now().Add(3 * time.Second); lock.IsLocked(err) && !there(newStore) && time.Now().Before(end); l, err = lock.Acquire(store) {
		time.Sleep(100 * time.Millisecond) // another gmsgcli may be at it
	}
	if there(newStore) { // it was, whatever became of the lock, which may have made the old folder again
		if err == nil {
			_ = l.Release()
		}
		if !there(filepath.Join(store, "accounts.json")) {
			_ = os.Remove(filepath.Join(store, "LOCK"))
			_ = os.Remove(store)
		}
		return nil
	}
	if lock.IsLocked(err) {
		return out.WithHint(errors.New("smscli is gmsgcli now, and its sync still runs: stop it, and gmsgcli takes over its phones and chats"),
			"Try: systemctl --user stop smscli-sync; gmsgcli doctor; systemctl --user enable --now gmsgcli-sync")
	}
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }()
	if old := filepath.Join(filepath.Dir(dir), "SMS"); there(old) {
		if there(dir) {
			return fmt.Errorf("smscli is gmsgcli now, and its chats move from %s to %s, but both are there: move one of them away", old, dir)
		}
		metas, err := filepath.Glob(filepath.Join(old, "*", ".smscli"))
		if err != nil {
			return err
		}
		for _, m := range metas {
			if err := os.Rename(m, filepath.Join(filepath.Dir(m), tool.MetaDir())); err != nil {
				return err
			}
		}
		if err := os.Rename(old, dir); err != nil {
			return err
		}
	}
	if err := os.Rename(store, newStore); err != nil {
		return err
	}
	if p, err := (skill.Skill{Tool: "smscli", References: agentSkill.References}).Default(); err == nil && p.State() != skill.Missing && p.State() != skill.Unmanaged {
		if _, err := p.Remove(); err == nil {
			if p, err := agentSkill.Default(); err == nil {
				_, _ = p.Install(false)
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil { // its service went with it
		_ = os.Remove(filepath.Join(home, ".config/systemd/user/default.target.wants/smscli-sync.service"))
	}
	logf("smscli is gmsgcli now: its phones, chats and agent skill are taken over, and the chats are in %s. Keep them live with `systemctl --user enable --now gmsgcli-sync`.", dir)
	return nil
}

func there(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
