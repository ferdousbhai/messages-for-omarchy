package tgarchiver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// fileCacheKey names a Telegram media file within one chat: photos and
// documents have separate 64-bit ID spaces.
type fileCacheKey struct {
	Chat   tgexport.PeerID `json:"chat"`
	Photo  bool            `json:"photo,omitempty"`
	FileID int64           `json:"file_id"`
}

type cacheEntry struct {
	fileCacheKey
	Path string `json:"path"`
}

type cacheLine struct {
	Set        *cacheEntry     `json:"set,omitempty"`
	Del        *fileCacheKey   `json:"del,omitempty"`
	ForgetChat tgexport.PeerID `json:"forget_chat,omitempty"`
}

// mediaCache remembers which local path inside a chat already holds a given
// Telegram photo or document ID, so repeated stickers, GIFs and photos point
// to one file on disk, matching Telegram Desktop's _fileCache.
type mediaCache struct {
	path string
	tmp  string
	logf func(string, ...any)

	mu     sync.Mutex
	byFile map[fileCacheKey]string
	lines  int
	whole  bool
}

func loadMediaCache(path, tmp string, logf func(string, ...any)) *mediaCache {
	c := &mediaCache{path: path, tmp: tmp, logf: logf, byFile: map[fileCacheKey]string{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	for len(data) > 0 {
		var line []byte
		line, data, _ = bytes.Cut(data, []byte("\n"))
		var l cacheLine
		if json.Unmarshal(line, &l) != nil {
			continue // cut short by a crash: safe to skip
		}
		c.lines++
		switch {
		case l.Set != nil && l.Set.FileID != 0 && isFile(l.Set.Path):
			c.byFile[l.Set.fileCacheKey] = l.Set.Path
		case l.Del != nil:
			delete(c.byFile, *l.Del)
		case l.ForgetChat != "":
			for k := range c.byFile {
				if k.Chat == l.ForgetChat {
					delete(c.byFile, k)
				}
			}
		}
	}
	if c.lines > 2*len(c.byFile)+1000 {
		c.whole = true
		c.mu.Lock()
		c.commitLocked(nil)
		c.mu.Unlock()
	}
	return c
}

// get returns the cached relative path for (chat, photo, fileID) if its file
// still exists on disk. A missing file is evicted so the caller fetches it.
func (c *mediaCache) get(chat *tgexport.Chat, photo bool, fileID int64) (string, bool) {
	if fileID == 0 || chat == nil {
		return "", false
	}
	k := fileCacheKey{Chat: chat.Peer(), Photo: photo, FileID: fileID}
	c.mu.Lock()
	rel, ok := c.byFile[k]
	c.mu.Unlock()
	if !ok {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(chat.Dir(), filepath.FromSlash(rel))); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.mu.Lock()
			if c.byFile[k] == rel {
				delete(c.byFile, k)
				c.commitLocked([]cacheLine{{Del: &k}})
			}
			c.mu.Unlock()
		}
		return "", false
	}
	return rel, true
}

func (c *mediaCache) put(chat tgexport.PeerID, photo bool, fileID int64, rel string) {
	if fileID == 0 || !isFile(rel) {
		return
	}
	k := fileCacheKey{Chat: chat, Photo: photo, FileID: fileID}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byFile[k] == rel {
		return
	}
	c.byFile[k] = rel
	c.commitLocked([]cacheLine{{Set: &cacheEntry{fileCacheKey: k, Path: rel}}})
}

func (c *mediaCache) evictPath(chat tgexport.PeerID, rel string) {
	if !isFile(rel) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var dels []cacheLine
	for k, p := range c.byFile {
		if k.Chat == chat && p == rel {
			delete(c.byFile, k)
			kc := k
			dels = append(dels, cacheLine{Del: &kc})
		}
	}
	if len(dels) > 0 {
		c.commitLocked(dels)
	}
}

func (c *mediaCache) forgetChat(chat tgexport.PeerID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	removed := false
	for k := range c.byFile {
		if k.Chat == chat {
			delete(c.byFile, k)
			removed = true
		}
	}
	if removed {
		c.commitLocked([]cacheLine{{ForgetChat: chat}})
	}
}

func (c *mediaCache) commitLocked(lines []cacheLine) {
	if !c.whole && len(lines) == 0 {
		return
	}
	var err error
	if c.whole || c.lines+len(lines) > 2*len(c.byFile)+1000 {
		err = fsutil.WriteAtomic(c.path, c.tmp, 0o600, func(w *bufio.Writer) error {
			enc := json.NewEncoder(w)
			for k, rel := range c.byFile {
				if err := enc.Encode(cacheLine{Set: &cacheEntry{fileCacheKey: k, Path: rel}}); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil {
			c.lines, c.whole = len(c.byFile), false
		}
	} else {
		var buf []byte
		for _, l := range lines {
			if data, merr := json.Marshal(l); merr == nil {
				buf = append(append(buf, data...), '\n')
			}
		}
		if len(buf) > 0 {
			var f *os.File
			if f, err = os.OpenFile(c.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
				_, err = f.Write(buf)
				if err == nil {
					err = f.Sync()
				}
				if cerr := f.Close(); err == nil {
					err = cerr
				}
				c.lines += len(lines)
			}
		}
	}
	if err != nil {
		c.whole = true
		if c.logf != nil {
			c.logf("warning: the media cache was not saved: %v", err)
		}
	}
}
