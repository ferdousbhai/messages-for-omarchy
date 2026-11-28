package tgexport

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MediaFile says what a downloaded document is, for naming it as Telegram
// Desktop would. The flags are the document's attributes: Video for a video
// that is not a round one, Round for a video message, Voice for a voice
// message. A GIF sent as a video is Video and Animated; it goes to
// video_files, as in an export.
type MediaFile struct {
	Name string // the document's own file name, if it has one
	// Ext is the extension (".mp4") for a name that has to be made up.
	// Without one, a video gets ".mov" and any other file ".unknown";
	// a voice message is ".ogg" unless Ext is ".mp3".
	Ext  string
	Date time.Time // the message's

	Video, Animated, Sticker, Voice, Round bool
}

// Folder is the subfolder the file belongs in.
func (m MediaFile) Folder() string {
	switch {
	case m.Video:
		return "video_files"
	case m.Animated:
		return "animations"
	case m.Sticker:
		return "stickers"
	case m.Voice:
		return "voice_messages"
	case m.Round:
		return "round_video_messages"
	}
	return "files"
}

// mediaNames is what a chat knows of its media files: the highest number
// each made-up name has reached, and which messages point to which file.
// (The paths handed out that may have no file yet are Chat.given, which
// outlives a reload.)
type mediaNames struct {
	counter map[string]int64
	refs    map[string][]int64 // relative path → ids of the messages naming it
}

// fileKeys are the message keys that hold the path of a file in the chat's
// folder, as they stand at the start of their line in result.json.
var fileKeys = [][]byte{
	[]byte(`   "photo": "`), []byte(`   "file": "`), []byte(`   "thumbnail": "`), []byte(`   "contact_vcard": "`),
}

// filePaths lists the files a message as written points to. A text cannot
// pass for one: a message's keys are each on a line of their own, and a
// line break inside a string is written as \n.
func filePaths(raw []byte) []string {
	var out []string
	for len(raw) > 0 {
		line, rest, _ := bytes.Cut(raw, []byte("\n"))
		raw = rest
		for _, key := range fileKeys {
			if !bytes.HasPrefix(line, key) {
				continue
			}
			var rel string
			lit := bytes.TrimSuffix(line[len(key)-1:], []byte(","))
			if json.Unmarshal(lit, &rel) == nil && rel != "" && !strings.HasPrefix(rel, "(") {
				out = append(out, rel)
			}
		}
	}
	return out
}

var mediaFolders = []string{"photos", "video_files", "animations", "stickers", "voice_messages", "round_video_messages", "files", "contacts"}

var numberedName = regexp.MustCompile(`^(photo|video|audio|file|contact)_(\d+)`)

// names reads the chat's media folders once for the numbers in use, and
// result.json once for the files its messages point to.
func (c *Chat) names() *mediaNames {
	if c.media != nil {
		return c.media
	}
	c.media = &mediaNames{counter: map[string]int64{}, refs: map[string][]int64{}}
	c.scanRefs()
	for _, folder := range mediaFolders {
		entries, _ := os.ReadDir(filepath.Join(c.dir(), folder))
		for _, e := range entries {
			if m := numberedName.FindStringSubmatch(e.Name()); m != nil {
				if n, err := strconv.ParseInt(m[2], 10, 64); err == nil {
					c.media.counter[m[1]] = max(c.media.counter[m[1]], n)
				}
			}
		}
	}
	return c.media
}

// numbered is the next made-up name of a kind: "photo_12@25-12-2024_18-30-05".
// Telegram Desktop numbers the media of one export run from 1; here the
// numbers go on from the highest the folder has.
func (c *Chat) numbered(kind string, date time.Time) string {
	names := c.names()
	names.counter[kind]++
	name := kind + "_" + strconv.FormatInt(names.counter[kind], 10)
	if !date.IsZero() {
		name += "@" + date.In(c.s.opts.Location).Format("02-01-2006_15-04-05")
	}
	return name
}

// free is the path Telegram Desktop gives a file when suggested is taken:
// " (1)", " (2)", ... put before the path's first dot. A path handed out
// stays taken, file or no file, for as long as the store is open.
func (c *Chat) free(suggested string) string {
	names := c.names()
	// Taken: promised to a download, named by a message (whose file may be
	// missing), or there.
	taken := func(rel string) bool {
		return c.given[rel] || len(names.refs[rel]) > 0 || exists(filepath.Join(c.dir(), filepath.FromSlash(rel)))
	}
	rel := suggested
	base, ext := suggested, ""
	if dot := strings.IndexByte(suggested, '.'); dot >= 0 {
		base, ext = suggested[:dot], suggested[dot:]
	}
	for n := 1; taken(rel); n++ {
		rel = fmt.Sprintf("%s (%d)%s", base, n, ext)
	}
	c.reserve(rel)
	return rel
}

func (c *Chat) reserve(rel string) {
	if c.given == nil {
		c.given = map[string]bool{}
	}
	c.given[rel] = true
}

// Reserve marks a path as handed out: for a caller that kept one over a
// restart (a download still queued) and must not see it given to another
// message.
func (c *Chat) Reserve(rel string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reserve(rel)
}

// scanRefs reads result.json through for the files its messages point to.
func (c *Chat) scanRefs() {
	if len(c.idx) == 0 {
		return
	}
	f, err := os.Open(c.path())
	if err != nil {
		return
	}
	defer f.Close()
	at := c.idx[0].off
	r := bufio.NewReaderSize(io.NewSectionReader(f, at, c.idx[len(c.idx)-1].end()-at), 256<<10)
	var buf []byte
	for _, sp := range c.idx {
		if _, err := r.Discard(int(sp.off - at)); err != nil {
			return
		}
		buf = slices.Grow(buf[:0], int(sp.n))[:sp.n]
		if _, err := io.ReadFull(r, buf); err != nil {
			return
		}
		at = sp.end()
		c.noteRefs(sp.id, buf)
	}
}

func (c *Chat) noteRefs(id int64, raw []byte) {
	for _, rel := range filePaths(raw) {
		if !slices.Contains(c.media.refs[rel], id) {
			c.media.refs[rel] = append(c.media.refs[rel], id)
		}
	}
}

// forgetRefs drops what messages that left, or were written anew, pointed
// to.
func (c *Chat) forgetRefs(gone map[int64]bool) {
	if c.media == nil || len(gone) == 0 {
		return
	}
	for rel, ids := range c.media.refs {
		ids = slices.DeleteFunc(ids, func(id int64) bool { return gone[id] })
		if len(ids) == 0 {
			delete(c.media.refs, rel)
		} else {
			c.media.refs[rel] = ids
		}
	}
}

// ReferencedByOthers reports whether a message other than id points to the
// file at rel: such a file must stay when message id goes.
func (c *Chat) ReferencedByOthers(rel string, id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.load() != nil {
		return true // not known: the file stays
	}
	for _, other := range c.names().refs[rel] {
		if other != id {
			return true
		}
	}
	return false
}

// SharedFiles lists the files more than one message points to, with those
// messages' ids. Nothing this package writes makes one; a version of the
// tool before it kept its promises over a restart could.
func (c *Chat) SharedFiles() map[string][]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.load() != nil {
		return nil
	}
	out := map[string][]int64{}
	for rel, ids := range c.names().refs {
		if len(ids) > 1 {
			out[rel] = slices.Clone(ids)
		}
	}
	return out
}

// PhotoPath is the path, relative to the chat's folder and with "/", that a
// message's photo is saved at and its "photo" points to:
// "photos/photo_3@25-12-2024_18-30-05.jpg".
func (c *Chat) PhotoPath(date time.Time) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.free("photos/" + c.numbered("photo", date) + ".jpg")
}

// FilePath is the path a document is saved at and "file" points to: its
// own name in the folder of its kind ("files/report.pdf",
// "stickers/sticker.webp"), with " (1)" and so on before the first dot when
// that is taken, or a made-up name when it has none
// ("voice_messages/audio_2@25-12-2024_18-30-05.ogg").
func (c *Chat) FilePath(m MediaFile) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	name := cleanFileName(m.Name)
	if m.Name == "" {
		switch ext := m.Ext; {
		case m.Voice:
			if ext != ".mp3" {
				ext = ".ogg"
			}
			name = c.numbered("audio", m.Date) + ext
		case m.Video:
			if ext == "" {
				ext = ".mov"
			}
			name = c.numbered("video", m.Date) + ext
		default:
			if ext == "" {
				ext = ".unknown"
			}
			name = c.numbered("file", m.Date) + ext
		}
	}
	return c.free(m.Folder() + "/" + name)
}

// ThumbnailPath is the path of a document's preview, for "thumbnail": the
// document's path with "_thumb.jpg" after it.
func (c *Chat) ThumbnailPath(file string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.free(file + "_thumb.jpg")
}

// ContactPath is the path of a shared contact's vCard, for "contact_vcard":
// "contacts/contact_1.vcard".
func (c *Chat) ContactPath() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.free("contacts/" + c.numbered("contact", time.Time{}) + ".vcard")
}

// cleanFileName makes a document's name safe to save under, the way
// Telegram Desktop does: characters no file system takes, control
// characters and invisible direction marks become "_", and a name that is
// empty or ends in a space or dot gets "_" after it.
func cleanFileName(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r < 0x20, strings.ContainsRune(`/\<>:"|?*`, r),
			r == 0x200e, r == 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return '_'
		}
		return r
	}, name)
	name = shortenFileName(name, fileNameBytes)
	if name == "" || strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		name += "_"
	}
	return path.Base(name)
}

// fileNameBytes leaves room, within a file system's 255 bytes, for the
// " (12)" of a name taken, a "_thumb.jpg" and a download's temporary
// suffix.
const fileNameBytes = 200

// shortenFileName cuts a name to at most max bytes at a character
// boundary, keeping its extension (the part from the last dot, if short).
func shortenFileName(name string, max int) string {
	if len(name) <= max {
		return name
	}
	ext := path.Ext(name)
	if len(ext) > 20 || len(ext) == len(name) {
		ext = ""
	}
	return truncateBytes(strings.TrimSuffix(name, ext), max-len(ext)) + ext
}
