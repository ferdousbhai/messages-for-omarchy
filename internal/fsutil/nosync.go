package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// NoSyncFile is the file that tells Omacloud (the owner's file sync) to
// leave a folder out: empty, at the top of the folder.
const NoSyncFile = ".nosync"

// NoSync puts the NoSyncFile in dir, if the folder is there and lacks one.
// The messages a tool saves are already kept by their own messenger, so
// they are not synced or backed up a second time.
func NoSync(dir string) error {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(dir, NoSyncFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}
