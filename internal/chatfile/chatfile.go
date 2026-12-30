// Package chatfile reads the messages of an archived chat (internal/archive)
// in the form every tool's `watch` and `messages` print: wacli's and
// the text tools' chats are both kept there.
package chatfile

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// Of describes the archived message id as it is now. Kind is "" for an empty
// line (an album header, a kind iOS can't show).
func Of(c *archive.Chat, id string) (watch.Message, bool) {
	row, e, ok := c.RowEntry(id)
	if !ok {
		return watch.Message{}, false
	}
	dir := c.Dir()
	return Build(dir, filepath.Base(filepath.Dir(dir)), c.JID(), c.Name(), row, e), true
}

// Build is Of for a row and entry already read, of the chat in dir.
func Build(dir, account, jid, name string, row archive.Row, e archive.Entry) watch.Message {
	m := watch.Message{
		Account: account,
		ID:      row.ID, Thread: jid, Chat: name, At: row.TS * 1000,
		From: e.Sender, FromMe: row.FromMe, Text: e.Text, Edited: e.Edited,
		Ref: filepath.Join(dir, archive.ChatFile),
	}
	switch {
	case e.Deleted != "":
		m.Kind, m.Text, m.Edited = "delete", "", false
	case e.Attachment != "":
		m.Kind, m.Media = "media", filepath.Join(dir, e.Attachment)
	case e.Omitted != "":
		m.Kind = "media"
	case e.System:
		m.Kind = "system"
	case e.Text != "":
		m.Kind = "text"
	}
	return m
}

// AsChange turns the message m into the change ("edit" or "delete") made
// to it at the given time.
func AsChange(m watch.Message, change string, at time.Time) watch.Message {
	m.ID += ":" + change + "-" + strconv.FormatInt(at.UnixMilli(), 10)
	m.Kind, m.At = change, at.UnixMilli()
	if change == "edit" {
		m.Edited = true
	}
	if change == "delete" {
		m.Text, m.Media, m.Edited = "", "", false
	}
	return m
}

// All is every message of a saved chat as it is now, oldest
// first, in the form `watch` prints: what `messages` reads. A message
// deleted for everyone is there as a "delete" with nothing in it, as its
// line in the chat's file is; empty lines are left out.
func All(c *archive.Chat) []watch.Message {
	n := c.Len()
	dir := c.Dir()
	account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
	out := make([]watch.Message, 0, n)
	for i := 0; i < n; i++ {
		if row, e, ok := c.AtEntry(i); ok {
			if m := Build(dir, account, jid, name, row, e); m.Kind != "" {
				out = append(out, m)
			}
		}
	}
	return out
}

// Page returns the same page as watch.Page(All(c),
// before, limit), walking newest-first so a bounded page of a large chat
// parses and builds only the entries it returns.
func Page(c *archive.Chat, before int64, limit int) []watch.Message {
	if before <= 0 && limit <= 0 {
		return watch.Page(All(c), before, limit)
	}
	n := c.Len()
	capHint := n
	if limit > 0 && limit < capHint {
		capHint = limit
	}
	dir := c.Dir()
	account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
	out := make([]watch.Message, 0, capHint)
	started := before <= 0
	for i := n - 1; i >= 0; i-- {
		if !started {
			r, ok := c.At(i)
			if !ok {
				continue
			}
			if r.TS*1000 > before {
				continue
			}
		}
		row, e, ok := c.AtEntry(i)
		if !ok {
			continue
		}
		m := Build(dir, account, jid, name, row, e)
		if m.Kind == "" {
			continue
		}
		if !started {
			if m.At > before {
				continue
			}
			started = true
		}
		out = append(out, m)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	slices.Reverse(out)
	return out
}

// PageFast returns the same page as Page, preferring
// in-memory loaded chats or byte-offset ReadAt tail-reading before falling
// back to loading the entire _chat.txt file.
func PageFast(ar *archive.Archive, jid string, before int64, limit int) ([]watch.Message, error) {
	if c, _, ok := ar.ChatIfLoaded(jid); ok {
		return Page(c, before, limit), nil
	}
	if before > 0 || limit > 0 {
		if info, ok := ar.Info(jid); ok {
			dir := filepath.Join(ar.Root(), info.Folder)
			account := filepath.Base(ar.Root())
			lines, _, _, used, err := ar.TailPage(jid, before, limit, func(r archive.Row, e archive.Entry) bool {
				return Build(dir, account, jid, info.Name, r, e).Kind != ""
			})
			if err != nil {
				return nil, err
			}
			if used {
				out := make([]watch.Message, len(lines))
				for i, l := range lines {
					out[i] = Build(dir, account, jid, info.Name, l.Row, l.Entry)
				}
				return out, nil
			}
		}
	}
	c, err := ar.Chat(jid)
	if err != nil {
		return nil, err
	}
	defer c.Unload()
	return Page(c, before, limit), nil
}

// EachNewest calls yield with the messages All has, newest first,
// one at a time, until yield returns false: nothing of the chat is copied,
// so a reader that stops early (search, once it has its hits) did only
// that much.
func EachNewest(c *archive.Chat, yield func(watch.Message) bool) {
	dir := c.Dir()
	account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
	for i := c.Len() - 1; i >= 0; i-- {
		r, e, ok := c.AtEntry(i)
		if !ok {
			if _, exists := c.At(i); !exists {
				return
			}
			continue
		}
		if m := Build(dir, account, jid, name, r, e); m.Kind != "" && !yield(m) {
			return
		}
	}
}

// Last is the chat's newest message, if it has one: a chat's line in
// a list says who wrote last and what.
func Last(c *archive.Chat) (watch.Message, bool) {
	dir := c.Dir()
	account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
	for i := c.Len() - 1; i >= 0; i-- {
		r, e, ok := c.AtEntry(i)
		if !ok {
			continue
		}
		if m := Build(dir, account, jid, name, r, e); m.Kind != "" {
			return m, true
		}
	}
	return watch.Message{}, false
}

// Since returns archived messages sent at or after since (unix ms),
// oldest first, as they are now: deleted messages and empty lines are left
// out, and edited ones come once, with their current text.
func Since(ar *archive.Archive, since int64) []watch.Message {
	sec := since / 1000
	var out []watch.Message
	for _, info := range ar.Chats() {
		st, err := os.Stat(filepath.Join(ar.Root(), info.Folder, archive.ChatFile))
		if err != nil || st.ModTime().Unix() < sec {
			continue // not written since then
		}
		c, err := ar.Chat(info.JID)
		if err != nil {
			continue
		}
		dir := c.Dir()
		account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
		for _, r := range c.Rows() {
			if r.TS < sec {
				continue
			}
			if row, e, ok := c.RowEntry(r.ID); ok {
				if m := Build(dir, account, jid, name, row, e); m.Kind != "delete" && m.Kind != "" {
					out = append(out, m)
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}
