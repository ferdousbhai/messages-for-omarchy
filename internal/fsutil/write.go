package fsutil

import (
	"bufio"
	"os"
	"path/filepath"
	"syscall"
)

// WriteAtomic replaces path with what fill writes. It writes a temp file in
// tmpDir (path's own directory when empty; it must be on the same
// filesystem), syncs it and renames it over path, so neither a reader nor a
// crash ever sees the file half written. A crash can leave the temp file in
// tmpDir; callers clear it (the archive empties its tmp folder on open).
func WriteAtomic(path, tmpDir string, mode os.FileMode, fill func(w *bufio.Writer) error) error {
	if tmpDir == "" {
		tmpDir = filepath.Dir(path)
	}
	tmp, err := os.CreateTemp(tmpDir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(tmp, 256<<10)
	err = fill(w)
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	Sync(filepath.Dir(path)) // the rename itself, through a power loss
	return nil
}

// WriteFile replaces path with data, as WriteAtomic does.
func WriteFile(path, tmpDir string, mode os.FileMode, data []byte) error {
	return WriteAtomic(path, tmpDir, mode, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// Lock takes the lock every process changing the file at path takes
// (path + ".lock", beside it; its folder is made), waiting for it, and
// returns what gives it back.
func Lock(path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		_ = lock.Close()
	}, nil
}

// Sync flushes a file, or a directory's entries (after a rename or a new
// file in it), to disk. Best effort: not every system can sync a directory.
func Sync(path string) {
	if f, err := os.Open(path); err == nil {
		_ = f.Sync()
		f.Close()
	}
}
