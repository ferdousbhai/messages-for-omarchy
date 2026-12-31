package fsutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// ReadJSON reads a bookkeeping file into v. One that isn't there leaves v as
// it is. One that can't be read is an error, never taken for an empty one:
// the next save would replace it.
func ReadJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(data, v)
	}
	if err != nil {
		return Unreadable(path, err)
	}
	return nil
}

// Unreadable is the error for a bookkeeping file that can't be read.
func Unreadable(path string, err error) error {
	return fmt.Errorf("%s can't be read (%w); restore it, or move it away to go on without what it holds", path, err)
}

// ReadLog returns the lines of a log written a line at a time, each on disk
// before it counts. A last line without its end was cut short by a crash and
// never counted: it is cut off, so the next one doesn't continue it.
func ReadLog(path string) ([][]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	whole := bytes.LastIndexByte(data, '\n') + 1
	if whole < len(data) {
		if err := os.Truncate(path, int64(whole)); err != nil {
			return nil, err
		}
	}
	if whole == 0 {
		return nil, nil
	}
	return bytes.Split(data[:whole-1], []byte("\n")), nil
}

// AppendLog adds data, a line with its end, to a log ReadLog reads. It is on
// disk when AppendLog returns nil; a failed write leaves nothing behind.
func AppendLog(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err != nil {
		return errors.Join(err, f.Truncate(st.Size()))
	}
	return nil
}
