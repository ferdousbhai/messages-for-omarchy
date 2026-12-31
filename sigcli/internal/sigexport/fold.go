package sigexport

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigjson"
)

// recover places what a stopped process left in the queue and folds it.
func (s *Store) recover() error {
	data, err := os.ReadFile(s.MetaPath(pendingFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err // a queue that cannot be read is not an empty one
	}
	if len(data) == 0 {
		return nil
	}
	if s.info == nil {
		return os.Remove(s.MetaPath(pendingFile)) // a queue for a file that is gone
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := bytes.Split(data, []byte("\n"))
	for i, line := range lines {
		if len(line) == 0 {
			continue
		}
		var rec queued
		err := json.Unmarshal(line, &rec)
		if err != nil && i == len(lines)-1 {
			continue // cut off: never acknowledged
		}
		var f *backuppb.Frame
		if err == nil {
			f, err = decodeFrame(rec.Frame)
		}
		if err != nil {
			return fsutil.Unreadable(s.MetaPath(pendingFile), fmt.Errorf("line %d: %w", i+1, err))
		}
		if err := s.place(rec, f); err != nil {
			return err
		}
	}
	if err := s.fold(true); err != nil {
		return err
	}
	s.saveIndexLocked()
	return nil
}

// place puts a queued record over the line it names, if the file still
// has it.
func (s *Store) place(rec queued, f *backuppb.Frame) error {
	var off int64
	var chat uint64
	switch rec.Kind {
	case "item":
		o, ok := s.items[ItemKey{Author: rec.Author, Sent: rec.Sent}]
		if !ok {
			return nil // removed already
		}
		cur, _, err := s.itemAt(o)
		if err != nil {
			return err
		}
		if cur != nil {
			chat = cur.ChatId
		}
		off = o
		if f != nil {
			it := f.GetChatItem()
			for _, k := range keysOf(it) {
				s.items[k] = off
			}
			if e, ok := s.chats[chat]; ok && (e.lastOff < 0 || it.GetDateSent() >= e.last) {
				e.last, e.lastOff, e.lastLen = it.GetDateSent(), off, 0
			}
		} else if e, ok := s.chats[chat]; ok && e.lastOff == off {
			e.lastOff, e.lastLen = -1, 0
		}
	case "recipient":
		e, ok := s.recipients[rec.ID]
		if !ok || f.GetRecipient() == nil {
			return nil
		}
		off, e.frame = e.off, f.GetRecipient()
	case "chat":
		e, ok := s.chats[rec.ID]
		switch {
		case !ok:
			return nil
		case f == nil: // the chat was deleted (RemoveChat)
			off = e.off
			s.forgetChat(rec.ID)
		case f.GetChat() == nil:
			return nil
		default:
			off, e.frame = e.off, f.GetChat()
		}
	case "account":
		if s.account == nil || f.GetAccount() == nil {
			return nil
		}
		off, s.account = s.accountOff, f.GetAccount()
	default:
		return nil
	}
	oldLen, err := s.headLen(off)
	if err != nil {
		return err
	}
	s.overlay[off] = &change{rec: rec, chat: chat, off: off, oldLen: oldLen, frame: f}
	return nil
}

// Flush folds what is queued into main.jsonl now: the changes to messages,
// and with all also those to head frames.
func (s *Store) Flush(all bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opts.ReadOnly || s.info == nil {
		return nil
	}
	return s.fold(all)
}

// NextFold returns how long until the next fold (or index flush) is due, or
// (0, false) when nothing is pending.
func (s *Store) NextFold(now time.Time) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opts.ReadOnly {
		return 0, false
	}
	if len(s.overlay) == 0 {
		if s.indexDirty {
			return FoldQuiet, true
		}
		return 0, false
	}
	var oldestItem, oldestHead time.Time
	items, heads := false, false
	for _, c := range s.overlay {
		if c.head() {
			if !heads || c.at.Before(oldestHead) {
				oldestHead, heads = c.at, true
			}
		} else if !items || c.at.Before(oldestItem) {
			oldestItem, items = c.at, true
		}
	}
	var due time.Time
	hasDue := false
	setDue := func(t time.Time) {
		if !hasDue || t.Before(due) {
			due, hasDue = t, true
		}
	}
	if heads {
		setDue(oldestHead.Add(HeadEvery))
	}
	if items {
		quiet := s.lastQ.Add(FoldQuiet)
		latest := oldestItem.Add(FoldLatest)
		if latest.Before(quiet) {
			setDue(latest)
		} else {
			setDue(quiet)
		}
	}
	if !hasDue {
		return 0, false
	}
	return max(due.Sub(now), 0), true
}

// MaybeFold folds what is due at now (see FoldQuiet, FoldLatest and
// HeadEvery). The sync calls it when due.
func (s *Store) MaybeFold(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opts.ReadOnly || len(s.overlay) == 0 {
		return nil
	}
	var oldestItem, oldestHead time.Time
	items, heads := false, false
	for _, c := range s.overlay {
		if c.head() {
			if !heads || c.at.Before(oldestHead) {
				oldestHead, heads = c.at, true
			}
		} else if !items || c.at.Before(oldestItem) {
			oldestItem, items = c.at, true
		}
	}
	switch {
	case heads && now.Sub(oldestHead) >= HeadEvery:
		return s.fold(true)
	case items && (now.Sub(s.lastQ) >= FoldQuiet || now.Sub(oldestItem) >= FoldLatest):
		return s.fold(false)
	}
	return nil
}

// failAt is where a test fails a write: a step of the fold, or of an
// append ("append-sync", "append-truncate").
func (s *Store) failAt(step string) error {
	if s.fail != nil {
		return s.fail(step)
	}
	return nil
}

// refs is the recipients a chat item names: its author, and whoever
// reacted, was quoted, voted, deleted it or was sent it, in its earlier
// revisions too.
func refs(it *backuppb.ChatItem) []uint64 {
	var out []uint64
	var walk func(x *backuppb.ChatItem)
	walk = func(x *backuppb.ChatItem) {
		out = append(out, x.AuthorId)
		for _, st := range x.GetOutgoing().GetSendStatus() {
			out = append(out, st.RecipientId)
		}
		var reactions []*backuppb.Reaction
		switch c := x.Item.(type) {
		case *backuppb.ChatItem_StandardMessage:
			reactions = c.StandardMessage.GetReactions()
			if q := c.StandardMessage.GetQuote(); q != nil {
				out = append(out, q.AuthorId)
			}
		case *backuppb.ChatItem_ContactMessage:
			reactions = c.ContactMessage.GetReactions()
		case *backuppb.ChatItem_StickerMessage:
			reactions = c.StickerMessage.GetReactions()
		case *backuppb.ChatItem_ViewOnceMessage:
			reactions = c.ViewOnceMessage.GetReactions()
		case *backuppb.ChatItem_DirectStoryReplyMessage:
			reactions = c.DirectStoryReplyMessage.GetReactions()
		case *backuppb.ChatItem_Poll:
			reactions = c.Poll.GetReactions()
			for _, o := range c.Poll.GetOptions() {
				for _, v := range o.GetVotes() {
					out = append(out, v.VoterId)
				}
			}
		case *backuppb.ChatItem_AdminDeletedMessage:
			out = append(out, c.AdminDeletedMessage.GetAdminId())
		}
		for _, r := range reactions {
			out = append(out, r.AuthorId)
		}
		for _, r := range x.Revisions {
			walk(r)
		}
	}
	walk(it)
	return out
}

// fold rewrites main.jsonl from the earliest changed line to the end, into
// a clone of the file, and renames the clone over it. Until the rename the
// file is the old one and the queue is whole; after it the file is the new
// one, and the queue (if a crash keeps it) only says again what the file
// has.
//
// It is also where the format's one rule of order is kept: a line may only
// name recipients that come before it. A changed message that now names a
// recipient from further down (someone who never wrote before reacts to an
// old message) has that recipient's line moved up to just before it.
func (s *Store) fold(includeHead bool) error {
	var chosen []*change
	for _, c := range s.overlay {
		if includeHead || !c.head() {
			chosen = append(chosen, c)
		}
	}
	if len(chosen) == 0 {
		return nil
	}
	sort.Slice(chosen, func(i, j int) bool { return chosen[i].off < chosen[j].off })
	lifted := map[*change]bool{}    // recipient lines that leave their place
	hosts := map[*change][]uint64{} // the recipients each message's line takes in front of it
	seen := map[uint64]bool{}
	for _, c := range chosen[:len(chosen):len(chosen)] {
		if c.rec.Kind != "item" || c.frame == nil {
			continue
		}
		for _, rid := range refs(c.frame.GetChatItem()) {
			e, ok := s.recipients[rid]
			if !ok || e.off <= c.off || seen[rid] {
				continue
			}
			seen[rid] = true
			hosts[c] = append(hosts[c], rid)
			from, waiting := s.overlay[e.off]
			if !waiting {
				n, err := s.headLen(e.off)
				if err != nil {
					return err
				}
				from = &change{rec: queued{Kind: "recipient", ID: rid}, off: e.off, oldLen: n}
			}
			lifted[from] = true
			if !waiting || !includeHead { // what waits there is a recipient's change: a head line
				chosen = append(chosen, from)
			}
		}
	}
	sort.Slice(chosen, func(i, j int) bool { return chosen[i].off < chosen[j].off })

	var frames []*backuppb.Frame
	for _, c := range chosen {
		for _, rid := range hosts[c] {
			frames = append(frames, &backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: s.recipients[rid].frame}})
		}
		if c.frame != nil && !lifted[c] {
			frames = append(frames, c.frame)
		}
	}
	rendered, err := sigjson.Lines(frames)
	if err != nil {
		return err
	}
	lines := make([]string, len(chosen)) // "" where the line goes
	pre := make([][]string, len(chosen)) // the recipient lines put in front of it
	for i, c := range chosen {
		for range hosts[c] {
			pre[i], rendered = append(pre[i], rendered[0]), rendered[1:]
		}
		if c.frame != nil && !lifted[c] {
			lines[i], rendered = rendered[0], rendered[1:]
		}
	}

	first := chosen[0].off
	tmp := s.MetaPath(foldFile)
	out, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp) // gone already when all went well
	write := func() error {
		if err := s.failAt("clone"); err != nil {
			return err
		}
		// A clone shares the file's data (btrfs, xfs, bcachefs): what
		// comes before the first changed line is then never copied.
		if s.cloned = !s.opts.NoClone && cloneFile(out, s.f) == nil; s.cloned {
			if err := out.Truncate(first); err != nil {
				return err
			}
		} else {
			if err := out.Truncate(0); err != nil {
				return err
			}
			if _, err := io.Copy(out, io.NewSectionReader(s.f, 0, first)); err != nil {
				return err
			}
		}
		if _, err := out.Seek(first, io.SeekStart); err != nil {
			return err
		}
		w := bufio.NewWriterSize(out, 1<<20)
		cur := first
		for i, c := range chosen {
			if _, err := io.Copy(w, io.NewSectionReader(s.f, cur, c.off-cur)); err != nil {
				return err
			}
			for _, l := range pre[i] {
				w.WriteString(l)
				w.WriteByte('\n')
			}
			if lines[i] != "" {
				w.WriteString(lines[i])
				w.WriteByte('\n')
			}
			cur = c.off + c.oldLen
			if i == 0 {
				if err := w.Flush(); err != nil {
					return err
				}
				if err := s.failAt("write"); err != nil {
					return err
				}
			}
		}
		if _, err := io.Copy(w, io.NewSectionReader(s.f, cur, s.size-cur)); err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		if err := s.failAt("sync"); err != nil {
			return err
		}
		return out.Sync()
	}
	err = write()
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = s.failAt("rename")
	}
	if err == nil {
		err = os.Rename(tmp, s.MainPath())
	}
	if err != nil {
		return err
	}
	fsutil.Sync(s.opts.Root)

	// The new file is the truth from here on.
	nf, err := os.OpenFile(s.MainPath(), os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		// The old inode was already replaced by rename; never append to it.
		s.f.Close()
		s.f = nil
		s.rescan = true
		return err
	}
	s.f.Close()
	s.f = nf
	s.rescan = false
	s.moved(chosen, lines, pre, hosts)
	if err := s.failAt("queue"); err != nil {
		return err
	}
	if err := s.rewriteQueue(); err != nil {
		return err
	}
	if len(s.overlay) == 0 {
		s.saveIndexLocked()
	}
	s.flushMirrorLocked()
	return nil
}

// moved brings the index in line with a fold: every line after a changed
// one starts earlier or later by what the changed ones shrank or grew.
func (s *Store) moved(chosen []*change, lines []string, pre [][]string, hosts map[*change][]uint64) {
	first := chosen[0].off
	before := make([]int64, len(chosen)+1) // before[i]: growth of chosen[:i]
	front := make([]int64, len(chosen))    // what was put in front of chosen[i]
	for i, c := range chosen {
		for _, l := range pre[i] {
			front[i] += int64(len(l)) + 1
		}
		n := int64(0)
		if lines[i] != "" {
			n = int64(len(lines[i])) + 1
		}
		before[i+1] = before[i] + front[i] + n - c.oldLen
	}
	// at returns where the line that started at off starts now, and
	// whether it is gone from there.
	at := func(off int64) (int64, bool) {
		if off < first {
			return off, false
		}
		i := sort.Search(len(chosen), func(i int) bool { return chosen[i].off >= off })
		if i < len(chosen) && chosen[i].off == off {
			return off + before[i] + front[i], lines[i] == ""
		}
		return off + before[i], false
	}
	// moveSpan returns the updated (offset, length) of a line after the fold,
	// and whether the line was removed.
	moveSpan := func(off int64, length uint32) (int64, uint32, bool) {
		if off < first {
			return off, length, false
		}
		i := sort.Search(len(chosen), func(i int) bool { return chosen[i].off >= off })
		if i < len(chosen) && chosen[i].off == off {
			if lines[i] == "" {
				return 0, 0, true
			}
			return off + before[i] + front[i], uint32(len(lines[i])), false
		}
		return off + before[i], length, false
	}
	for k, off := range s.items {
		n, gone := at(off)
		if gone {
			delete(s.items, k)
		} else if n != off {
			s.items[k] = n
		}
	}
	for _, r := range s.recipients {
		r.off, _ = at(r.off)
	}
	for _, c := range s.chats {
		c.off, _ = at(c.off)
		if c.lastOff >= 0 {
			if n, nl, gone := moveSpan(c.lastOff, c.lastLen); gone {
				c.lastOff, c.lastLen = -1, 0
			} else {
				c.lastOff, c.lastLen = n, nl
			}
		}
		if len(c.spans) > 0 {
			kept := c.spans[:0]
			for _, sp := range c.spans {
				n, nl, gone := moveSpan(sp.off, sp.length)
				if !gone {
					sp.off, sp.length = n, nl
					kept = append(kept, sp)
				}
			}
			c.spans = kept
		}
	}
	s.accountOff, _ = at(s.accountOff)
	for i, c := range chosen {
		delete(s.overlay, c.off)
		if e, ok := s.chats[c.chat]; ok && lines[i] == "" && c.rec.Kind == "item" {
			e.items--
		}
		// The recipients moved up sit where the message's line began.
		start := c.off + before[i]
		for j, rid := range hosts[c] {
			s.recipients[rid].off = start
			start += int64(len(pre[i][j])) + 1
		}
	}
	rest := make(map[int64]*change, len(s.overlay))
	for _, c := range s.overlay {
		c.off, _ = at(c.off)
		rest[c.off] = c
	}
	s.overlay = rest
	s.size += before[len(chosen)]
	s.indexDirty = true
	s.signalDirty()
}

// rewriteQueue leaves in the queue only what still waits.
func (s *Store) rewriteQueue() error {
	if s.queue != nil {
		s.queue.Close()
		s.queue = nil
	}
	rest := make([]*change, 0, len(s.overlay))
	for _, c := range s.overlay {
		rest = append(rest, c)
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].off < rest[j].off })
	return fsutil.WriteAtomic(s.MetaPath(pendingFile), "", 0o600, func(w *bufio.Writer) error {
		for _, c := range rest {
			line, err := json.Marshal(c.rec)
			if err != nil {
				return err
			}
			w.Write(line)
			w.WriteByte('\n')
		}
		return nil
	})
}
