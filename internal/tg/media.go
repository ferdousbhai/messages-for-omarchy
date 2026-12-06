package tg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

var (
	// ErrNoFile is a file reference with nothing to download: view-once and
	// timed media have none, since the sender chose that it leaves no copy.
	ErrNoFile = errors.New("media has no file to download")
	// ErrFileReferenceExpired: the file's reference is too old. Fetch the
	// message again (Messages) and download from the fresh one.
	ErrFileReferenceExpired = errors.New("file reference expired")
)

// DownloadFile saves the file ref points to (a photo's largest size, or a
// document) to path. The directory must exist. The file is written beside
// path under a temporary name and renamed when complete, so path never
// holds a partial download; cancelling ctx stops it and removes the
// temporary file. Self-destructing media never yields a FileRef, so it
// cannot be fetched.
func (c *Client) DownloadFile(ctx context.Context, ref FileRef, path string) error {
	if ref.IsZero() {
		return ErrNoFile
	}
	c.mu.Lock()
	l := c.live
	c.mu.Unlock()
	if l == nil {
		return ErrNotConnected
	}
	var location tg.InputFileLocationClass
	if ref.Photo {
		location = &tg.InputPhotoFileLocation{
			ID: ref.ID, AccessHash: ref.AccessHash, FileReference: ref.FileReference, ThumbSize: ref.Size,
		}
	} else {
		location = &tg.InputDocumentFileLocation{
			ID: ref.ID, AccessHash: ref.AccessHash, FileReference: ref.FileReference, ThumbSize: ref.Size,
		}
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.part")
	if err != nil {
		return err
	}
	// One stream, part after part: slower than gotd's parallel mode and
	// kinder to the account.
	_, err = l.download(location).Stream(ctx, tmp)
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
		if tgerr.Is(err, "FILE_REFERENCE_EXPIRED", "FILE_REFERENCE_INVALID", "FILE_REFERENCE_EMPTY") {
			return fmt.Errorf("%w (%v)", ErrFileReferenceExpired, err)
		}
		return fmt.Errorf("download: %w", err)
	}
	return nil
}
