package tgexport

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// journal is what an append saves before it overwrites the end of
// result.json: enough to put the file back as it was, and to tell a file
// that this append was cut short in from any other.
type journal struct {
	Ino  uint64 `json:"ino"`  // the result.json it is about
	Off  int64  `json:"off"`  // where the append writes from
	Tail []byte `json:"tail"` // what stood from Off to the end of the file
	Data []byte `json:"data"` // what the append writes there
}

// writeJournal saves j for the chat, synced, over the journal of the
// append before (which is complete, or this one would not have begun).
func (c *Chat) writeJournal(j journal) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	path := c.journalPath()
	isNew := !exists(path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && isNew {
		fsutil.Sync(filepath.Dir(path)) // the file's name, the first time
	}
	return err
}

// recoverAppend undoes an append that a crash cut short (see append). It
// acts only on a file that is exactly that: the journal's file, holding
// from the journal's offset on a mix of the bytes that were there and the
// bytes the append was writing. A journal that is itself cut short was
// never acted on; a file that has the whole append, or none of it, or was
// rewritten since, is left alone.
func (c *Chat) recoverAppend(path string) error {
	data, err := os.ReadFile(c.journalPath())
	var j journal
	if err != nil || json.Unmarshal(data, &j) != nil {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	size := fi.Size() - j.Off
	if inode(fi) != j.Ino || size < 0 || size > int64(max(len(j.Data), len(j.Tail))) {
		return nil
	}
	rest := make([]byte, size)
	if _, err := f.ReadAt(rest, j.Off); err != nil {
		return err
	}
	if bytes.Equal(rest, j.Data) || bytes.Equal(rest, j.Tail) {
		return nil
	}
	for i, b := range rest {
		written := i < len(j.Data) && b == j.Data[i]
		old := i < len(j.Tail) && b == j.Tail[i]
		// Some file systems show zeros where a file had grown but its
		// bytes had not reached the disk.
		unwritten := i >= len(j.Tail) && b == 0
		if !written && !old && !unwritten {
			return nil
		}
	}
	c.s.opts.Logf("%s: undoing an append that was cut short", c.info.Folder)
	if _, err := f.WriteAt(j.Tail, j.Off); err != nil {
		return err
	}
	if err := f.Truncate(j.Off + int64(len(j.Tail))); err != nil {
		return err
	}
	return f.Sync()
}
