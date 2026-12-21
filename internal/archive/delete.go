package archive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// A chat deleted on WhatsApp is deleted here too (`wacli delete-chat`, or
// "Delete chat" on another device): DeleteChat takes it away altogether,
// and Cut takes out what came up to a time when later messages stay.

// DeleteChat takes the chat away altogether: its folder, its index (and
// any index set aside from it), the media of its messages deleted for
// everyone (.wacli/deleted/<folder>), its marks in no-file.json and its
// record in chats.json. What is unwritten of it is dropped, and the Chat
// value anyone holds answers ErrChatGone from then on; a message that comes
// later begins the chat anew, in a folder of its own. It reports the
// chat's record as it was, and false for a chat that isn't saved.
//
// The record is marked first (Deleting), so that Open finishes a deletion
// a crash interrupted. Then, in one step under the archive's lock, the
// chat's files move into .wacli/tmp (which Open empties) and its record
// goes: nothing finds the chat in between. They are removed from there
// after. A file that can't be moved or removed is reported, and the chat
// is gone from the record all the same: nothing writes to it again.
func (a *Archive) DeleteChat(jid string) (ChatInfo, bool, error) {
	if a.opts.ReadOnly {
		return ChatInfo{}, false, ErrReadOnly
	}
	a.mu.Lock()
	if _, ok := a.meta[jid]; !ok {
		a.mu.Unlock()
		return ChatInfo{}, false, nil
	}
	c, _ := a.chatLocked(jid)
	a.mu.Unlock()

	// The chat's lock before the archive's, as everywhere: no write of it
	// is under way while it goes.
	c.mu.Lock()
	defer c.mu.Unlock()
	a.mu.Lock()
	info, ok := a.meta[jid]
	if !ok || info != c.info || c.gone {
		a.mu.Unlock()
		return ChatInfo{}, false, nil // deleted meanwhile
	}
	info.Deleting = true
	if err := a.saveMetaLocked(); err != nil {
		info.Deleting = false
		a.mu.Unlock()
		return ChatInfo{}, false, err
	}
	trash, err := os.MkdirTemp(a.TmpDir(), "deleted-chat-")
	var left []string // what didn't move: removed where it is
	for i, path := range a.chatFiles(*info) {
		if err == nil {
			err := os.Rename(path, filepath.Join(trash, fmt.Sprint(i)))
			if err == nil || errors.Is(err, os.ErrNotExist) {
				continue
			}
		}
		left = append(left, path)
	}
	fsutil.Sync(a.opts.Root)
	delete(a.chats, jid)
	delete(a.meta, jid)
	c.gone, c.loaded, c.dirty = true, false, false
	c.rows, c.entries, c.byID, c.heldOlder = nil, nil, nil, nil
	c.pending, c.pendingByID, c.pendingTS = nil, nil, nil
	var errs []error
	if _, marked := a.noFile[jid]; marked {
		delete(a.noFile, jid)
		errs = append(errs, a.saveNoFileLocked())
	}
	errs = append(errs, a.saveMetaLocked()) // if this fails, Open finishes it
	a.mu.Unlock()

	a.lastSentMu.Lock()
	delete(a.lastSent, jid)
	a.lastSentMu.Unlock()

	if trash != "" {
		left = append(left, trash)
	}
	for _, path := range left {
		if err := os.RemoveAll(path); err != nil {
			errs = append(errs, fmt.Errorf("deleting %s: %w", info.Folder, err))
		}
	}
	was := *info
	was.Deleting = false
	return was, true, errors.Join(errs...)
}

// chatFiles is what a chat leaves on disk beside its record: its folder,
// its media set aside, its index and any index set aside from it. Only
// plain names are taken from the record: never a path out of the account
// folder.
func (a *Archive) chatFiles(info ChatInfo) []string {
	var out []string
	for _, folder := range []string{info.Folder, info.PrevFolder} {
		if plainName(folder) {
			out = append(out, a.path(folder), a.metaPath("deleted", folder))
		}
	}
	index := a.metaPath(indexDir, indexFileName(info.JID))
	aside, _ := filepath.Glob(globEscape(index) + ".orphaned-*")
	return append(append(out, index), aside...)
}

// removeChatFiles removes what a deleted chat leaves on disk.
func (a *Archive) removeChatFiles(info ChatInfo) error {
	var errs []error
	for _, path := range a.chatFiles(info) {
		if err := os.RemoveAll(path); err != nil {
			errs = append(errs, err)
		}
	}
	fsutil.Sync(a.opts.Root)
	if len(errs) > 0 {
		return fmt.Errorf("deleting %s: %w", info.Folder, errors.Join(errs...))
	}
	return nil
}

// plainName reports a name of a file or folder right inside another.
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name
}

// globEscape makes path match only itself in filepath.Glob.
func globEscape(path string) string {
	out := make([]rune, 0, len(path))
	for _, r := range path {
		switch r {
		case '*', '?', '[', '\\':
			out = append(out, '\\')
		}
		out = append(out, r)
	}
	return string(out)
}

// finishDeletes completes the deletions a crash interrupted (Deleting).
// Read-only, it only leaves those chats out.
func (a *Archive) finishDeletes() error {
	changed := false
	noFileChanged := false
	for jid, info := range a.meta {
		if !info.Deleting {
			continue
		}
		if !a.opts.ReadOnly {
			if err := a.removeChatFiles(*info); err != nil {
				a.problem(err.Error())
				a.opts.Logf("warning: %v", err)
			}
		}
		delete(a.meta, jid)
		if _, had := a.noFile[jid]; had {
			delete(a.noFile, jid)
			noFileChanged = true
		}
		changed = true
	}
	if changed && !a.opts.ReadOnly {
		err := a.saveMetaLocked()
		if noFileChanged {
			err = errors.Join(err, a.saveNoFileLocked())
		}
		return err
	}
	return nil
}

// Cut takes out of the chat every entry sent at or before upTo (unix
// seconds), with their files: what a chat deleted on another device keeps
// when messages came after the delete. The media of its messages deleted
// for everyone (.wacli/deleted/<folder>) goes too: it can't be told by
// time, and nearly all of it is older. It returns the rows taken out.
//
// The cut is written at once, even during a Hold, _chat.txt before the
// index, with the cut recorded in chats.json first (Cutting): after a
// crash at any point, loading the chat finishes it (finishCut).
func (c *Chat) Cut(upTo int64) ([]Row, error) {
	if c.a.opts.ReadOnly {
		return nil, ErrReadOnly
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.useLocked(); err != nil {
		return nil, err
	}
	c.mergeLocked()
	if c.dirty {
		// What is unwritten goes first, in its own order (see flushLocked).
		if err := c.flushLocked(); err != nil {
			return nil, err
		}
	}
	var gone []Row
	var files []string
	rows, entries := c.rows[:0:0], c.entries[:0:0]
	for i, r := range c.rows {
		if r.TS > upTo {
			rows, entries = append(rows, r), append(entries, c.entries[i])
			continue
		}
		gone = append(gone, r)
		if e, err := c.parseLocked(r.ID, c.entries[i]); err == nil && ownFile(e.Attachment) {
			files = append(files, e.Attachment)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	// Recorded before the entries go: the cut (finished on load after a
	// crash) and their files (deleted once the entries are off the disk).
	c.a.mu.Lock()
	c.info.Cutting = upTo
	had := len(c.info.RemovedMedia)
	c.info.RemovedMedia = append(c.info.RemovedMedia, files...)
	err := c.a.saveMetaLocked()
	if err != nil {
		c.info.Cutting, c.info.RemovedMedia = 0, c.info.RemovedMedia[:had]
	}
	c.a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c.rows, c.entries = rows, entries
	for _, r := range gone {
		delete(c.heldOlder, r.ID)
	}
	c.reindex()
	c.dirty = true
	if err := c.flushLocked(); err != nil {
		return gone, err // out of memory's entries; the next write takes them off the disk
	}
	c.a.unmarkNoFiles(c.info.JID, gone)
	if err := os.RemoveAll(c.deletedDirLocked()); err != nil {
		return gone, err
	}
	return gone, nil
}

// unmarkNoFiles forgets the marks of entries that are gone (best effort,
// as unmarkNoFile).
func (a *Archive) unmarkNoFiles(jid string, rows []Row) {
	a.mu.Lock()
	defer a.mu.Unlock()
	changed := false
	for _, r := range rows {
		if a.noFile[jid][r.ID] {
			delete(a.noFile[jid], r.ID)
			changed = true
		}
	}
	if !changed {
		return
	}
	if len(a.noFile[jid]) == 0 {
		delete(a.noFile, jid)
	}
	_ = a.saveNoFileLocked()
}
