package tgarchiver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// Changing a message that is not the chat's newest rewrites its whole
// result.json. One file arriving, one reaction, one edit at a time, a chat
// of a hundred thousand messages with twenty thousand files would be
// written out twenty thousand times. So such changes wait, a chat's
// together, and are written in one rewrite: after FlushEvery, or longer for
// a large file (see window), at shutdown, and before anything that removes
// messages or reads the chat back.
//
// Meanwhile the change is in memory, where every read here finds it
// (current), and in .tgcli/changes.jsonl, a log added to before the change
// counts as made: a crash loses none. result.json itself is a few seconds behind;
// `watch` is told of a change only once it is there.

// change is a saved message as it should be, not yet in result.json.
type change struct {
	msg   *tgexport.Message
	drop  []string // files the message had before and has no more
	after []func() // run once it is written
}

type chatChanges struct {
	msgs  map[int64]*change
	since time.Time     // when the oldest was made
	wait  time.Duration // how long it may wait
}

// changes is every chat's waiting changes. The archiver's mu guards it.
type changes struct {
	path   string
	tmp    string
	logf   func(string, ...any)
	lines  int // lines in the log
	chats  map[tgexport.PeerID]*chatChanges
	failed time.Time // when a write of result.json last failed, for the log
}

// writeRate bounds what batching a chat's changes costs: a result.json is
// rewritten at most once per its size at this many bytes a second, and at
// least every maxWindow.
const (
	writeRate = 1 << 20
	maxWindow = time.Minute
)

// changeLine is one line of the log: a message as it should be, or that a
// chat's changes so far are written.
type changeLine struct {
	Chat    tgexport.PeerID `json:"chat"`
	Message string          `json:"message,omitempty"` // as result.json will have it
	Written bool            `json:"written,omitempty"`
}

func loadChanges(path, tmp string, loc *time.Location, logf func(string, ...any)) *changes {
	c := &changes{path: path, tmp: tmp, logf: logf, chats: map[tgexport.PeerID]*chatChanges{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	for len(data) > 0 {
		var line []byte
		line, data, _ = bytes.Cut(data, []byte("\n"))
		var l changeLine
		if json.Unmarshal(line, &l) != nil {
			continue // cut short by a crash: the change was not made
		}
		c.lines++
		if l.Written {
			delete(c.chats, l.Chat)
			continue
		}
		if m, err := tgexport.DecodeMessage([]byte(l.Message), loc); err == nil {
			c.chat(l.Chat).msgs[m.ID] = &change{msg: m}
		}
	}
	return c
}

func (c *changes) chat(peer tgexport.PeerID) *chatChanges {
	cc, ok := c.chats[peer]
	if !ok {
		cc = &chatChanges{msgs: map[int64]*change{}}
		c.chats[peer] = cc
	}
	return cc
}

// add puts a line at the end of the log, on disk when it returns.
func (c *changes) add(l changeLine) error {
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(c.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	c.lines++
	return err
}

// referencesOther reports whether any unflushed change for peer (other than
// messages in ignore) points to rel, so deleting messages never removes a
// shared file before another message's reference hits result.json.
func (c *changes) referencesOther(peer tgexport.PeerID, rel string, ignore ...int64) bool {
	cc, ok := c.chats[peer]
	if !ok {
		return false
	}
	for mid, ch := range cc.msgs {
		if slices.Contains(ignore, mid) || ch.msg == nil {
			continue
		}
		for _, p := range files(ch.msg) {
			if p == rel {
				return true
			}
		}
	}
	return false
}

// waiting counts the changes not yet written.
func (c *changes) waiting() int {
	n := 0
	for _, cc := range c.chats {
		n += len(cc.msgs)
	}
	return n
}

// compactOver is how many lines beyond twice the waiting changes the log
// may hold before it is written anew with only those (a variable for tests).
var compactOver = 64

// compact writes the log anew, holding only the changes still waiting.
// While one chat or another always has a change waiting the log never
// starts over by itself, and would only grow.
func (c *changes) compact(loc *time.Location) error {
	err := fsutil.WriteAtomic(c.path, c.tmp, 0o600, func(w *bufio.Writer) error {
		enc := json.NewEncoder(w)
		for peer, cc := range c.chats {
			for _, ch := range cc.msgs {
				if err := enc.Encode(changeLine{Chat: peer, Message: string(ch.msg.Encode(loc))}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		c.lines = c.waiting()
	}
	return err
}

// written notes that peer's changes are in result.json. With none left
// waiting the log starts anew.
func (c *changes) written(peer tgexport.PeerID, loc *time.Location) error {
	delete(c.chats, peer)
	switch {
	case len(c.chats) == 0:
		c.lines = 0
		err := os.Remove(c.path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	case c.lines > 2*c.waiting()+compactOver:
		return c.compact(loc)
	}
	return c.add(changeLine{Chat: peer, Written: true})
}

// current is message id as it is now: with its waiting change, if it has
// one, else as result.json has it. The bytes are how it is (or will be)
// written. A message result.json holds but this package cannot read comes
// as nil with its bytes. Called with mu held.
func (a *Archiver) current(chat *tgexport.Chat, id int64) (*tgexport.Message, []byte, error) {
	loc := a.store.Location()
	if cc, ok := a.changes.chats[chat.Peer()]; ok {
		if ch, ok := cc.msgs[id]; ok {
			raw := ch.msg.Encode(loc)
			m, err := tgexport.DecodeMessage(raw, loc) // a copy: the caller changes it
			return m, raw, err
		}
	}
	raw, err := chat.Raw(id)
	if err != nil {
		return nil, nil, err
	}
	m, _ := tgexport.DecodeMessage(raw, loc)
	return m, raw, nil
}

// window is how long a chat's changes may wait: FlushEvery, and for a large
// result.json as long as writing it once at writeRate takes, up to
// maxWindow.
func (a *Archiver) window(chat *tgexport.Chat) time.Duration {
	wait := a.opts.FlushEvery
	if st, err := os.Stat(filepath.Join(chat.Dir(), tgexport.ResultFile)); err == nil {
		wait = max(wait, time.Duration(st.Size())*time.Second/writeRate)
	}
	return min(wait, max(maxWindow, a.opts.FlushEvery))
}

// hold makes m, a message the chat already has, what the message now is:
// recorded at once, written to result.json with the chat's other waiting
// changes. after runs once it is written. Called with mu held.
func (a *Archiver) hold(chat *tgexport.Chat, m *tgexport.Message, drop []string, after ...func()) error {
	cc := a.changes.chat(chat.Peer())
	prev, had := cc.msgs[m.ID]
	ch := &change{msg: m, drop: drop, after: after}
	if had {
		ch.drop, ch.after = append(prev.drop, drop...), append(prev.after, after...)
	}
	cc.msgs[m.ID] = ch
	if len(cc.msgs) == 1 && !had {
		cc.since, cc.wait = time.Now(), a.window(chat)
	}
	if err := a.changes.add(changeLine{Chat: chat.Peer(), Message: string(m.Encode(a.store.Location()))}); err != nil {
		// Not recorded: not made. The caller fails, and tries again.
		if had {
			cc.msgs[m.ID] = prev
		} else {
			delete(cc.msgs, m.ID)
		}
		return err
	}
	a.touch()
	return nil
}

// flushChat writes a chat's waiting changes, with more messages to add or
// replace and ids to take out, in one rewrite of result.json. Called with
// mu held.
func (a *Archiver) flushChat(chat *tgexport.Chat, more []*tgexport.Message, remove []int64) error {
	peer := chat.Peer()
	cc := a.changes.chats[peer]
	put := make([]*tgexport.Message, 0, len(more))
	var after []func()
	if cc != nil {
		gone := map[int64]bool{}
		for _, id := range remove {
			gone[id] = true
		}
		for id, ch := range cc.msgs {
			// A change is to a message the chat holds. One that is no
			// longer there (deleted, with the note that its changes were
			// written lost to a crash) is not put back by its change.
			if !chat.Has(id) {
				continue
			}
			for _, rel := range ch.drop {
				after = append(after, func() { a.dropFile(chat, rel, id) })
			}
			if gone[id] {
				continue // removed: it is not announced as changed
			}
			put = append(put, ch.msg)
			after = append(after, ch.after...)
		}
	}
	put = append(put, more...) // the later of an id given twice is written
	if len(put) == 0 && len(remove) == 0 {
		if cc != nil {
			if err := a.changes.written(peer, a.store.Location()); err != nil {
				a.logf("warning: %s: %v", a.changes.path, err)
			}
		}
		return nil
	}
	if _, err := chat.Change(put, remove); err != nil {
		return err
	}
	if cc != nil {
		if err := a.changes.written(peer, a.store.Location()); err != nil {
			// Written all the same; a restart writes them once more.
			a.logf("warning: %s: %v", a.changes.path, err)
		}
	}
	for _, f := range after {
		f()
	}
	return nil
}

// Flush writes every waiting change now.
func (a *Archiver) Flush() { a.flush(time.Time{}) }

func (a *Archiver) flush(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for peer, cc := range a.changes.chats {
		if !now.IsZero() && now.Sub(cc.since) < cc.wait {
			continue
		}
		chat, err := a.store.Chat(peer)
		if err == nil {
			err = a.flushChat(chat, nil, nil)
		}
		if err != nil && time.Since(a.changes.failed) > time.Minute {
			// They stay recorded, and are tried again with the next.
			a.changes.failed = time.Now()
			a.logf("warning: changes to %s are waiting to be written: %v", peer, err)
		}
	}
}
