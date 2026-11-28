package tgexport

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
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

// mediaNames is what a chat remembers of its media files: the highest
// number each made-up name has reached, and the paths handed out that may
// have no file yet.
type mediaNames struct {
	counter map[string]int64
	given   map[string]bool
}

var mediaFolders = []string{"photos", "video_files", "animations", "stickers", "voice_messages", "round_video_messages", "files", "contacts"}

var numberedName = regexp.MustCompile(`^(photo|video|audio|file|contact)_(\d+)`)

// names reads the chat's media folders once for the numbers in use.
func (c *Chat) names() *mediaNames {
	if c.media != nil {
		return c.media
	}
	c.media = &mediaNames{counter: map[string]int64{}, given: map[string]bool{}}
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
	taken := func(rel string) bool {
		return names.given[rel] || exists(filepath.Join(c.dir(), filepath.FromSlash(rel)))
	}
	rel := suggested
	base, ext := suggested, ""
	if dot := strings.IndexByte(suggested, '.'); dot >= 0 {
		base, ext = suggested[:dot], suggested[dot:]
	}
	for n := 1; taken(rel); n++ {
		rel = fmt.Sprintf("%s (%d)%s", base, n, ext)
	}
	names.given[rel] = true
	return rel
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
	if name == "" || strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		name += "_"
	}
	return path.Base(name)
}
