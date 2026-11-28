package tgarchiver

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// sharedChecked marks an account folder looked through for files that two
// messages point to.
const sharedChecked = "shared-files-checked"

// repairShared undoes, once per account folder, what a version of this
// tool before 0.28.1 could do: after a restart it could give the path
// promised to a waiting download to another message with the same file name
// (every sticker is "sticker.webp"), so that two messages point to one
// file, which holds the bytes of whichever was fetched last. Each such
// message is asked for again and its file fetched to a path of its own;
// the shared file goes once no message points to it.
//
// It reads every result.json once, so it is done once: nothing written
// since makes such a pair.
func (a *Archiver) repairShared(ctx context.Context) {
	marker := a.metaPath(sharedChecked)
	if _, err := os.Stat(marker); err == nil {
		return
	}
	found := 0
	for _, info := range a.store.Chats() {
		if ctx.Err() != nil {
			return
		}
		chat, err := a.store.Chat(info.Peer)
		if err != nil {
			continue // listed by doctor; looked at when it can be read
		}
		peer, ok := TGPeer(info.Peer)
		for rel, ids := range chat.SharedFiles() {
			if !ok {
				break
			}
			found++
			ask := make([]int, len(ids))
			for i, id := range ids {
				ask[i] = int(id)
			}
			page, err := a.conn.Messages(ctx, peer, ask)
			if err != nil {
				a.logf("%s: %s is shared by %d messages and could not be put right now (%v); it is looked at again at the next start", info.Folder, rel, len(ids), err)
				return
			}
			if err := a.refetch(chat, page, rel); err != nil {
				a.logf("%s: %v", info.Folder, err)
				return
			}
			a.rest(ctx, a.opts.PagePause)
		}
	}
	if found > 0 {
		a.logf("%d files that two messages pointed to are being fetched again, one for each message", found)
	}
	_ = os.WriteFile(marker, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
}

// timersChecked marks an account folder whose messages all had their
// auto-delete timers recorded when they were saved.
const timersChecked = "timers-checked"

// olderVersion reports a folder saved into by a version before 0.28.1,
// which recorded no auto-delete timers, did not look for deletes after a
// gap, and could leave a file unfetched for good. A folder with no chats
// yet has nothing from it.
func (a *Archiver) olderVersion() bool {
	if _, err := os.Stat(a.metaPath(timersChecked)); err == nil {
		return false
	}
	if len(a.store.Chats()) == 0 {
		a.markTimersChecked()
		return false
	}
	return true
}

func (a *Archiver) markTimersChecked() {
	_ = os.WriteFile(a.metaPath(timersChecked), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
}

// recheckOlderVersion has every chat of such a folder compared with
// Telegram once, in the background and at history's pace: what is gone
// there is removed, timers are recorded, and files left unfetched are
// queued. It is noted in history.json, so it is carried through restarts.
func (a *Archiver) recheckOlderVersion() {
	if !a.legacy.Swap(false) {
		return
	}
	n := 0
	for _, info := range a.store.Chats() {
		if !a.included(info.Type) {
			continue
		}
		if chat, err := a.store.Chat(info.Peer); err == nil {
			if _, last, ok := chat.Bounds(); ok {
				a.hist.addRecheck(info.Peer, int(last)+1)
				n++
			}
		}
	}
	a.logf("this folder was saved by an older tgcli: the messages of %d chats are compared with Telegram once (deleted or timed-out ones removed, files left behind fetched)", n)
	a.markTimersChecked()
}

// refetch makes each of the messages wait for its file again, at a path of
// its own, and drops shared, the file they pointed to, once none does.
func (a *Archiver) refetch(chat *tgexport.Chat, page tg.Page, shared string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.media.commit()
	n := a.names(page.Peers)
	var again []*tgexport.Message
	for i := range page.Messages {
		it := a.convert(&page.Messages[i], n)
		old, _, err := a.current(chat, it.em.ID)
		if err != nil || old == nil {
			continue
		}
		// Only its file's place changes: the rest stays as saved.
		switch {
		case old.Photo != nil && old.Photo.Path == shared && it.em.Photo != nil:
			old.Photo.Path = it.em.Photo.Path
		case old.File != nil && old.File.Path == shared && it.em.File != nil:
			old.File.Path = it.em.File.Path
		default:
			continue
		}
		again = append(again, old)
		a.media.sync(chat.Peer(), old.ID, it.fetch)
	}
	if len(again) == 0 {
		return nil
	}
	if err := a.flushChat(chat, again, nil); err != nil {
		return err
	}
	if !chat.ReferencedByOthers(shared, 0) {
		a.removeFile(chat, filepath.ToSlash(shared))
	}
	return nil
}
