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
	// ErrSelfDestructing is view-once or timed media, which this tool never
	// fetches or saves: the sender chose that it leaves no copy.
	ErrSelfDestructing = errors.New("self-destructing media is not downloaded")
	// ErrNoFile is media with nothing to download (a poll, a location, a
	// document without a thumbnail).
	ErrNoFile = errors.New("media has no file to download")
	// ErrFileReferenceExpired: the file's reference is too old. Fetch the
	// message again (Messages) and download from the fresh one.
	ErrFileReferenceExpired = errors.New("file reference expired")
)

// DownloadMedia saves a message's photo (its largest size) or document to
// path. The directory must exist. The file is written beside path under a
// temporary name and renamed when complete, so path never holds a partial
// download; cancelling ctx stops it and removes the temporary file.
func (c *Client) DownloadMedia(ctx context.Context, m *Media, path string) error {
	if m == nil {
		return ErrNoFile
	}
	if m.SelfDestruct {
		return ErrSelfDestructing
	}
	switch {
	case m.Photo != nil:
		return c.DownloadFile(ctx, m.Photo.File, path)
	case m.Document != nil:
		return c.DownloadFile(ctx, m.Document.File, path)
	}
	return ErrNoFile
}

// DownloadThumbnail saves a document's largest thumbnail (a JPEG) to path.
// Telegram Desktop's export keeps one for videos, GIFs, stickers and files
// that have one; photos have none of their own.
func (c *Client) DownloadThumbnail(ctx context.Context, m *Media, path string) error {
	if m == nil || m.Document == nil {
		return ErrNoFile
	}
	if m.SelfDestruct {
		return ErrSelfDestructing
	}
	return c.DownloadFile(ctx, m.Document.Thumb, path)
}

// DownloadFile saves the file ref points to, as DownloadMedia does. It is
// for a caller that queued a FileRef to retry later. Self-destructing media
// never yields a FileRef, so it cannot be fetched this way either.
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
	// At most Options.DownloadParallelism downloads run at once; the rest
	// wait here, and stop waiting when ctx is done.
	select {
	case c.downloads <- struct{}{}:
		defer func() { <-c.downloads }()
	case <-ctx.Done():
		return ctx.Err()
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
