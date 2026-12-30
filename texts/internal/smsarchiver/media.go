package smsarchiver

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

func (a *Archiver) folder() string { return filepath.Base(a.o.Root) }

func (a *Archiver) chatPath(info archive.ChatInfo) string {
	return filepath.Join(a.o.Root, info.Folder, archive.ChatFile)
}

func mediaType(m string) string {
	kind, _, _ := strings.Cut(m, "/")
	switch {
	case m == "image/gif":
		return "gif"
	case kind == "image", kind == "video", kind == "audio":
		return kind
	}
	return "document"
}

// exts is the endings of the types phones send, which the system's own list
// may not have or may name oddly.
var exts = map[string]string{
	"image/jpeg": ".jpg", "image/jpg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp", "image/heic": ".heic",
	"video/mp4": ".mp4", "video/3gpp": ".3gp", "video/webm": ".webm",
	"audio/aac": ".aac", "audio/amr": ".amr", "audio/mp4": ".m4a", "audio/mpeg": ".mp3", "audio/ogg": ".ogg", "audio/3gpp": ".3gp",
	"text/vcard": ".vcf", "text/x-vcard": ".vcf", "application/pdf": ".pdf",
}

func ext(m string) string {
	if e := exts[m]; e != "" {
		return e
	}
	if list, _ := mime.ExtensionsByType(m); len(list) > 0 {
		return list[0]
	}
	return ""
}

func fileName(pos int, at time.Time, f gm.Media) string {
	kind := mediaType(f.Mime)
	name := f.Name
	if kind == "document" {
		if name == "" {
			name = "document"
		}
		if filepath.Ext(name) == "" {
			name += ext(f.Mime)
		}
		return archive.AttachmentName(pos, kind, at, name)
	}
	name = archive.AttachmentName(pos, kind, at, "")
	if e := ext(f.Mime); e != "" {
		name = strings.TrimSuffix(name, filepath.Ext(name)) + e
	}
	return name
}

// countPending counts the files still to be fetched, and those given up.
func (a *Archiver) countPending() {
	n := 0
	for _, info := range a.ar.Chats() {
		n += len(a.det.waiting(info.JID))
	}
	a.pending.Store(int64(n))
	if n > 0 {
		wake(a.media)
	}
}

// fetch downloads the files that wait, newest chats' first come, each a few
// times before it is left for the next start.
func (a *Archiver) fetch(ctx context.Context) {
	var next <-chan time.Time
	due := map[string]time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.media:
		case <-next:
		}
		next = nil
		soonest := time.Time{}
		for _, info := range a.ar.Chats() {
			for _, id := range a.det.waiting(info.JID) {
				if ctx.Err() != nil {
					return
				}
				key := info.JID + "|" + id
				a.mu.Lock()
				tried, up := a.tries[key], a.status.Connected
				a.mu.Unlock()
				if !up {
					soonest = time.Now().Add(retryAfter)
					continue
				}
				if tried > len(fetchAgain) {
					continue
				}
				if tried > 0 && time.Now().Before(due[key]) {
					if soonest.IsZero() || due[key].Before(soonest) {
						soonest = due[key]
					}
					continue
				}
				err := a.fetchOne(ctx, info.JID, id, tried == len(fetchAgain))
				a.touch()
				if err == nil {
					a.fetched(info.JID, id)
					continue
				}
				if ctx.Err() != nil {
					return
				}
				a.mu.Lock()
				a.tries[key] = tried + 1
				a.mu.Unlock()
				if tried < len(fetchAgain) {
					due[key] = time.Now().Add(fetchAgain[tried])
					if soonest.IsZero() || due[key].Before(soonest) {
						soonest = due[key]
					}
				} else {
					a.o.Logf("a file could not be fetched (%v); the next start tries again", err)
					a.fetched(info.JID, id)
				}
			}
		}
		a.recount()
		if !soonest.IsZero() {
			next = time.After(max(time.Until(soonest), 50*time.Millisecond))
		}
	}
}

// recount is how many files are still to be fetched in this run.
func (a *Archiver) recount() {
	n, lost := 0, 0
	for _, info := range a.ar.Chats() {
		for _, id := range a.det.waiting(info.JID) {
			a.mu.Lock()
			if a.tries[info.JID+"|"+id] > len(fetchAgain) {
				lost++
			} else {
				n++
			}
			a.mu.Unlock()
		}
	}
	a.pending.Store(int64(n))
	a.mu.Lock()
	a.status.LostMedia = lost
	a.mu.Unlock()
}

var errPreview = errors.New("the phone has sent only a preview so far")

// fetchOne puts a message's file into its chat's folder. The phone uploads
// a file in full only when asked; last takes the preview if it never did.
func (a *Archiver) fetchOne(ctx context.Context, chat, id string, last bool) error {
	f := a.det.get(chat, id).Fetch
	if f == nil {
		return nil
	}
	settle := func(why string) error {
		_, err := a.det.set(chat, id, false, func(d *Detail) { d.Fetch, d.GaveUp = nil, why })
		return err
	}
	if a.o.MaxFileBytes > 0 && f.Size > a.o.MaxFileBytes {
		return settle(fmt.Sprintf(tool.Text("larger than the %d MB {TOOL}_MAX_FILE_MB allows"), a.o.MaxFileBytes>>20))
	}
	a.mu.Lock()
	phone, ok := a.st.phoneID(id)
	a.mu.Unlock()
	if !ok {
		return settle("it was on the phone before this one")
	}
	why := ""
	if f.ID == "" || f.Thumb {
		m, err := a.o.Conn.Upload(ctx, phone, f.Part)
		if err != nil && !(last && f.Thumb) {
			return err
		}
		for _, x := range m.Media {
			if x.Part == f.Part && x.ID != "" && !x.Thumb {
				f = &x
			}
		}
		if f.ID == "" || f.Thumb && !last {
			return errPreview // the upload comes as a message of its own
		}
		if f.Thumb {
			why = "only a preview: the phone did not upload the file"
		}
	}
	tmp, err := os.CreateTemp(a.ar.TmpDir(), "media-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = a.o.Conn.Download(ctx, *f, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	c, err := a.ar.Chat(chat)
	if err != nil {
		return err
	}
	row, ok := c.Row(id)
	if !ok { // deleted meanwhile
		return settle("")
	}
	if _, err := c.PlaceAttachment(id, tmp.Name(), fileName(c.Position(id), time.Unix(row.TS, 0), *f)); err != nil {
		return err
	}
	if err := c.Flush(); err != nil {
		return err
	}
	return settle(why)
}
