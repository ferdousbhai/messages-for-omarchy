// Package sigexport keeps one Signal account's folder in the layout and
// format of Signal's own plaintext export:
//
//	<root>/main.jsonl          line 1 BackupInfo, then one backup Frame per line
//	<root>/metadata.json       {"version":1}
//	<root>/files/ab/abcd….jpg  attachments, named by the hash of their content
//	<root>/.sigcli/            sigcli's bookkeeping (not part of the export)
//
// Every line is rendered by libsignal's exporter (internal/sigjson). What
// is new is appended as one whole line. What changes an earlier line (an
// edit, a reaction, a delete, a read flag, a contact's new name) first goes
// to a small fsynced queue, .sigcli/pending.jsonl, and is folded into
// main.jsonl a moment later: the file is rewritten from the earliest changed
// line to its end into a clone, and the clone renamed over it. A reader, or
// a crash, sees the file before the change or after it, never in between.
//
// The package knows frames and files; it knows nothing of the network.
package sigexport

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigjson"
)

const (
	MainFile     = "main.jsonl"
	MetadataFile = "metadata.json"
	FilesDir     = "files"
	MetaDir      = ".sigcli" // the account folder's bookkeeping

	pendingFile = "pending.jsonl"
	foldFile    = "main.jsonl.fold"
	importFile  = "main.jsonl.import"
	// chatIDsFile holds the highest chat id given out, once a chat was
	// removed: the file no longer says it, and a chat's id is never given
	// to another (the app, a draft, a link may still name it).
	chatIDsFile = "chat-ids"

	// metadata is what Signal Desktop and iOS write: no newline.
	metadata = `{"version":1}`
)

// How soon a queued change reaches main.jsonl. A change to a message is
// folded once the queue has been quiet for FoldQuiet, and at the latest
// FoldLatest after it was queued. A change to a head frame (a recipient, a
// chat, the account) rewrites nearly the whole file, so those wait up to
// HeadEvery; until then the file is valid and shows the older name.
var (
	FoldQuiet  = 2 * time.Second
	FoldLatest = 30 * time.Second
	HeadEvery  = 15 * time.Minute
)

// ItemKey names a message the way Signal does: who wrote it (the author's
// recipient id in this file) and when it was sent. An edited message
// answers to the timestamp of each of its revisions.
type ItemKey struct {
	Author uint64
	Sent   uint64
}

// Options opens a Store.
type Options struct {
	Root     string
	ReadOnly bool // look only, maybe beside the sync that owns the folder
	Logf     func(format string, args ...any)
	// NoClone makes the fold copy instead of cloning (what a filesystem
	// without reflinks gets anyway). For tests and benchmarks.
	NoClone bool
}

// ChatStat is what the file holds of one chat.
type ChatStat struct {
	Chat  *backuppb.Chat
	Items int
	Last  uint64 // dateSent of its newest item, unix ms
}

type chatEntry struct {
	frame         *backuppb.Chat
	off           int64
	items         int
	last          uint64
	lastOff       int64 // byte offset of the newest item line, or -1 when unknown
	lastLen       uint32
	spans         []itemSpan // sorted by (origSent ASC, off ASC); nil when lazy in ReadOnly
	spansDirty    bool
	idxSpansPos   int64
	idxSpansCount uint32
}

type recipientEntry struct {
	frame *backuppb.Recipient
	off   int64
}

// Store is an account folder, open.
type Store struct {
	mu   sync.Mutex
	opts Options
	f    *os.File // main.jsonl; nil until the file exists
	size int64

	info       *backuppb.BackupInfo
	account    *backuppb.AccountData
	accountOff int64
	recipients map[uint64]*recipientEntry
	chats      map[uint64]*chatEntry
	byRecip    map[uint64]uint64 // recipient id → chat id
	items      map[ItemKey]int64 // → the offset of its line
	maxRecip   uint64
	maxChat    uint64
	selfID     uint64
	bulk       bool

	queue   *os.File
	batch   bool                    // the queue is synced once, at the end of a batch (RemoveItems)
	overlay map[int64]*change       // by the offset of the line each replaces
	lastQ   time.Time               // when the queue last grew
	fail    func(step string) error // tests: fail a write (failAt)
	rescan  bool                    // a failed write left the file's end unknown
	cloned  bool                    // the last fold cloned the file

	mainIno             uint64
	mainMtimeNS         int64
	itemsLoaded         bool
	idxKeysOff          int64
	idxIno              uint64
	idxSize             int64
	indexDirty          bool
	mirrorDirty         map[uint64]bool
	mirrorAllDirty      bool
	mirrorTracked       map[string]bool
	mirrorTrackedLoaded bool
	dirty               chan struct{} // buffered(1), signaled when overlay or index becomes dirty
}

// Open opens (and, unless read-only, makes) the account folder at
// opts.Root, reads main.jsonl if there is one, and finishes whatever a
// crash left in the change queue.
func Open(opts Options) (*Store, error) {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	s := &Store{opts: opts, overlay: map[int64]*change{}, dirty: make(chan struct{}, 1)}
	s.reset()
	if !opts.ReadOnly {
		for _, d := range []string{opts.Root, s.MetaPath("")} {
			if err := fsutil.EnsurePrivateDir(d); err != nil {
				return nil, err
			}
		}
		// What a crash left half made.
		_ = os.Remove(s.MetaPath(foldFile))
		_ = os.Remove(s.MetaPath(importFile))
		_ = os.RemoveAll(s.MetaPath("tmp"))
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	if opts.ReadOnly {
		return s, nil
	}
	if err := s.recover(); err != nil {
		s.Close()
		return nil, err
	}
	s.mu.Lock()
	if s.info != nil {
		if err := s.syncMirrorAllLocked(); err != nil {
			s.mirrorAllDirty = true
			s.opts.Logf("updating chat mirrors: %v", err)
		}
	}
	s.mu.Unlock()
	return s, nil
}

func (s *Store) reset() {
	s.info, s.account, s.accountOff = nil, nil, 0
	s.recipients = map[uint64]*recipientEntry{}
	s.chats = map[uint64]*chatEntry{}
	s.byRecip = map[uint64]uint64{}
	s.items = map[ItemKey]int64{}
	s.maxRecip, s.maxChat, s.selfID, s.size = 0, 0, 0, 0
	s.mainIno, s.mainMtimeNS, s.itemsLoaded = 0, 0, true
	s.idxKeysOff, s.idxIno, s.idxSize, s.indexDirty = 0, 0, 0, false
	s.mirrorDirty, s.mirrorAllDirty = map[uint64]bool{}, false
	s.mirrorTracked, s.mirrorTrackedLoaded = nil, false
}

func (s *Store) signalDirty() {
	if s.dirty == nil {
		return
	}
	select {
	case s.dirty <- struct{}{}:
	default:
	}
}

// Dirty returns a channel signaled whenever a change is queued for folding or
// main.jsonl grows so background loops can sleep without polling.
func (s *Store) Dirty() <-chan struct{} { return s.dirty }

// Root is the account folder.
func (s *Store) Root() string { return s.opts.Root }

// MainPath is the account's main.jsonl.
func (s *Store) MainPath() string { return filepath.Join(s.opts.Root, MainFile) }

// MetaPath is a bookkeeping file's path in the folder's .sigcli/.
func (s *Store) MetaPath(name string) string { return filepath.Join(s.opts.Root, MetaDir, name) }

// Exists reports whether the folder has a main.jsonl yet.
func (s *Store) Exists() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info != nil
}

// load opens main.jsonl and builds the index from its lines.
func (s *Store) load() error {
	flag := os.O_RDWR | os.O_APPEND
	if s.opts.ReadOnly {
		flag = os.O_RDONLY
	}
	f, err := os.OpenFile(s.MainPath(), flag, 0o600)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	s.reset()
	s.f = f
	fi, serr := f.Stat()
	if serr == nil && s.loadIndex(f, fi) {
		if raw, err := os.ReadFile(s.MetaPath(chatIDsFile)); err == nil {
			if n, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); err == nil {
				s.maxChat = max(s.maxChat, n)
			}
		}
		return nil
	}
	end, err := scan(f, func(off int64, line []byte) error { return s.indexLine(off, line) })
	if err != nil {
		f.Close()
		s.f = nil
		return fmt.Errorf("%s: %w", s.MainPath(), err)
	}
	s.size = end
	for _, c := range s.chats {
		c.ensureSorted()
	}
	if raw, err := os.ReadFile(s.MetaPath(chatIDsFile)); err == nil {
		if n, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); err == nil {
			s.maxChat = max(s.maxChat, n)
		}
	}
	if s.opts.ReadOnly {
		if serr == nil && fi.Size() == end {
			s.saveIndexLocked()
		}
		return nil
	}
	// A last line without its newline was being written when the process
	// died: it was never acknowledged, and will be delivered again.
	if serr == nil && fi.Size() > end {
		s.opts.Logf("dropping a line cut off at the end of %s", MainFile)
		if err := f.Truncate(end); err != nil {
			f.Close()
			s.f = nil
			return err
		}
	}
	s.saveIndexLocked()
	return nil
}

// scan calls fn for every whole line from the start of f, and returns
// where the last whole line ends.
func scan(f *os.File, fn func(off int64, line []byte) error) (int64, error) {
	br := bufio.NewReaderSize(io.NewSectionReader(f, 0, 1<<62), 1<<20)
	var off int64
	var long []byte
	for {
		frag, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long = append(long[:0], frag...)
			for errors.Is(err, bufio.ErrBufferFull) {
				frag, err = br.ReadSlice('\n')
				long = append(long, frag...)
			}
			frag = long
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return off, nil // a fragment without a newline is not a line
			}
			return off, err
		}
		if err := fn(off, frag[:len(frag)-1]); err != nil {
			return off, fmt.Errorf("at byte %d: %w", off, err)
		}
		off += int64(len(frag))
	}
}

var (
	prefItem      = []byte(`{"chatItem":{`)
	prefRecipient = []byte(`{"recipient":`)
	prefChat      = []byte(`{"chat":`)
	prefAccount   = []byte(`{"account":`)
	hasRevisions  = []byte(`"revisions":[`)
)

// indexLine notes what one line of the file is.
func (s *Store) indexLine(off int64, line []byte) error {
	switch {
	case off == 0:
		info, err := sigjson.ParseInfo(line)
		if err != nil {
			return fmt.Errorf("line 1 is not a BackupInfo: %w", err)
		}
		s.info = info
	case bytes.HasPrefix(line, prefItem):
		chat, keys, err := itemKeys(line)
		if err != nil {
			return err
		}
		s.indexItem(off, uint32(len(line)), chat, keys)
	case bytes.HasPrefix(line, prefRecipient), bytes.HasPrefix(line, prefChat), bytes.HasPrefix(line, prefAccount):
		f, err := sigjson.Parse(line)
		if err != nil {
			return err
		}
		s.indexHead(off, f)
	}
	return nil
}

func (s *Store) indexItem(off int64, lineLen uint32, chat uint64, keys []ItemKey) {
	for _, k := range keys {
		s.items[k] = off
	}
	if c, ok := s.chats[chat]; ok && len(keys) > 0 {
		c.items++
		if c.lastOff < 0 || keys[0].Sent >= c.last {
			c.last, c.lastOff, c.lastLen = keys[0].Sent, off, lineLen
		}
		orig := keys[0].Sent
		if len(keys) > 1 {
			orig = keys[1].Sent
		}
		if n := len(c.spans); n > 0 {
			prev := c.spans[n-1]
			if orig < prev.origSent || (orig == prev.origSent && off < prev.off) {
				c.spansDirty = true
			}
		}
		c.spans = append(c.spans, itemSpan{origSent: orig, off: off, length: lineLen})
	}
}

func (s *Store) indexHead(off int64, f *backuppb.Frame) {
	switch it := f.Item.(type) {
	case *backuppb.Frame_Account:
		s.account, s.accountOff = it.Account, off
	case *backuppb.Frame_Recipient:
		r := it.Recipient
		s.recipients[r.Id] = &recipientEntry{frame: r, off: off}
		s.maxRecip = max(s.maxRecip, r.Id)
		if r.GetSelf() != nil {
			s.selfID = r.Id
		}
	case *backuppb.Frame_Chat:
		c := it.Chat
		s.chats[c.Id] = &chatEntry{frame: c, off: off, lastOff: -1}
		s.byRecip[c.RecipientId] = c.Id
		s.maxChat = max(s.maxChat, c.Id)
	}
}

// itemHeader reads a chat item line's leading chatId, authorId and dateSent
// without a JSON parser.
func itemHeader(line []byte) (chat, author, sent uint64, rest []byte, err error) {
	rest = line[len(prefItem):]
	var vals [3]uint64
	for i, name := range []string{`"chatId":"`, `"authorId":"`, `"dateSent":"`} {
		if !bytes.HasPrefix(rest, []byte(name)) {
			continue // zero is left out
		}
		rest = rest[len(name):]
		end := bytes.IndexByte(rest, '"')
		if end < 0 {
			return 0, 0, 0, nil, errors.New("a chat item line that is not as libsignal writes them")
		}
		if vals[i], err = strconv.ParseUint(string(rest[:end]), 10, 64); err != nil {
			return 0, 0, 0, nil, err
		}
		rest = bytes.TrimPrefix(rest[end+1:], []byte(","))
	}
	return vals[0], vals[1], vals[2], rest, nil
}

// itemKeys reads a chat item line's chat and the keys it answers to: its
// own (first) and its revisions'. libsignal writes the three fields first
// and in this order, so the common line is read without a JSON parser.
func itemKeys(line []byte) (chat uint64, keys []ItemKey, err error) {
	chat, author, sent, rest, err := itemHeader(line)
	if err != nil {
		return 0, nil, err
	}
	keys = []ItemKey{{Author: author, Sent: sent}}
	if !bytes.Contains(rest, hasRevisions) {
		return chat, keys, nil
	}
	f, err := sigjson.Parse(line)
	if err != nil {
		return 0, nil, err
	}
	return chat, keysOf(f.GetChatItem()), nil
}

// keysOf is the keys an item answers to: its own first.
func keysOf(it *backuppb.ChatItem) []ItemKey {
	keys := []ItemKey{{Author: it.AuthorId, Sent: it.DateSent}}
	for _, r := range it.Revisions {
		keys = append(keys, ItemKey{Author: it.AuthorId, Sent: r.DateSent})
	}
	return keys
}

// Create writes a new main.jsonl (and metadata.json): the first line from
// info, then frames. The account data frame must be the first of them. It
// is for an account linked without a history transfer; see Import.
func (s *Store) Create(info *backuppb.BackupInfo, frames []*backuppb.Frame) error {
	i := 0
	return s.Import(info, func() ([]byte, error) {
		if i == len(frames) {
			return nil, io.EOF
		}
		b, err := proto.Marshal(frames[i])
		i++
		return b, err
	})
}

// Import writes a new main.jsonl from a backup's frames as they are (next
// returns one serialized Frame at a time, then io.EOF): the frames a phone
// sends when a device is linked with "Transfer message history" go into the
// file untouched, with the phone's own ids. The file appears, whole, only
// when every frame was written.
func (s *Store) Import(info *backuppb.BackupInfo, next func() ([]byte, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.info != nil {
		return errors.New("the folder already has a main.jsonl")
	}
	first, err := sigjson.InfoLine(info)
	if err != nil {
		return err
	}
	err = fsutil.WriteAtomic(filepath.Join(s.opts.Root, MetadataFile), s.MetaPath(""), 0o600, func(w *bufio.Writer) error {
		_, err := w.WriteString(metadata)
		return err
	})
	if err != nil {
		return err
	}
	tmp, err := os.OpenFile(s.MetaPath(importFile), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	w := bufio.NewWriterSize(tmp, 1<<20)
	w.WriteString(first + "\n")
	var batch []byte
	n := 0
	flush := func() error {
		lines, err := sigjson.RawLines(batch, n)
		if err != nil {
			return err
		}
		for _, l := range lines {
			if l != "" { // "" is a disappearing message: never written
				w.WriteString(l)
				w.WriteByte('\n')
			}
		}
		batch, n = batch[:0], 0
		return nil
	}
	for {
		frame, err := next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err == nil {
			batch = protowire.AppendBytes(batch, frame)
			if n++; n >= 1000 {
				err = flush()
			}
		}
		if err != nil {
			tmp.Close()
			return err
		}
	}
	err = flush()
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.MainPath())
	}
	if err != nil {
		return err
	}
	fsutil.Sync(s.opts.Root)
	if err := s.load(); err != nil {
		return err
	}
	if err := s.syncMirrorAllLocked(); err != nil {
		s.mirrorAllDirty = true
		s.opts.Logf("updating chat mirrors: %v", err)
	}
	return nil
}

// Account is the account data frame, as it will be once folded.
func (s *Store) Account() *backuppb.AccountData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.account
}

// SelfID is the recipient id of the account itself (0 before there is a
// file).
func (s *Store) SelfID() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selfID
}

// Recipient returns the recipient with this id, as it will be once folded.
// The frame is shared: don't change it.
func (s *Store) Recipient(id uint64) (*backuppb.Recipient, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.recipients[id]
	if !ok {
		return nil, false
	}
	return r.frame, true
}

// Recipients returns every recipient, by id.
func (s *Store) Recipients() []*backuppb.Recipient {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*backuppb.Recipient, 0, len(s.recipients))
	for _, r := range s.recipients {
		out = append(out, r.frame)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Id < out[j].Id })
	return out
}

// LowerLast sets the chat's newest sent time to to, when that is lower:
// for its newest message having been removed. The caller found to in the
// file, with the removal folded in.
func (s *Store) LowerLast(chat, to uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.chats[chat]; ok && to < e.last {
		e.last, e.lastOff, e.lastLen = to, -1, 0
	}
}

// LastItem returns the chat's newest saved item (as it will be once folded),
// reading only that line from disk when its offset is known.
func (s *Store) LastItem(chat uint64) (*backuppb.ChatItem, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[chat]
	if !ok || c.items == 0 || (c.last == 0 && c.lastOff < 0) || s.f == nil || s.rescan {
		return nil, false, nil
	}
	if c.lastOff < 0 {
		if err := s.findMissingLastOffsLocked(); err != nil {
			return nil, false, err
		}
		if c.lastOff < 0 {
			return nil, false, nil
		}
	}
	it, _, err := s.itemAtLen(c.lastOff, c.lastLen)
	return it, err == nil && it != nil, err
}

// LastItems returns the newest saved item of every chat that has one, reading
// only one line per chat when offsets are known.
func (s *Store) LastItems() (map[uint64]*backuppb.ChatItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil || s.rescan {
		return map[uint64]*backuppb.ChatItem{}, nil
	}
	for _, c := range s.chats {
		if c.items > 0 && c.lastOff < 0 && c.last > 0 {
			if err := s.findMissingLastOffsLocked(); err != nil {
				return nil, err
			}
			break
		}
	}
	out := make(map[uint64]*backuppb.ChatItem, len(s.chats))
	for id, c := range s.chats {
		if c.lastOff < 0 {
			continue
		}
		it, _, err := s.itemAtLen(c.lastOff, c.lastLen)
		if err != nil {
			return nil, err
		}
		if it != nil {
			out[id] = it
		}
	}
	return out, nil
}

func (s *Store) findMissingLastOffsLocked() error {
	want := map[uint64]*chatEntry{}
	for id, c := range s.chats {
		if c.items > 0 && c.lastOff < 0 {
			c.last, c.lastLen = 0, 0
			want[id] = c
		}
	}
	if len(want) == 0 {
		return nil
	}
	_, err := scan(s.f, func(off int64, line []byte) error {
		if ch, overlaid := s.overlay[off]; overlaid {
			if ch.frame == nil {
				return nil
			}
			it := ch.frame.GetChatItem()
			if it == nil {
				return nil
			}
			if e := want[it.ChatId]; e != nil && (e.lastOff < 0 || it.DateSent >= e.last) {
				e.last, e.lastOff, e.lastLen = it.DateSent, off, 0
			}
			return nil
		}
		if chat, sent, ok := LineChatSent(line); ok {
			if e := want[chat]; e != nil && (e.lastOff < 0 || sent >= e.last) {
				e.last, e.lastOff, e.lastLen = sent, off, uint32(len(line))
			}
		}
		return nil
	})
	return err
}

// Chats returns every chat, by id, with what the file holds of it.
func (s *Store) Chats() []ChatStat {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ChatStat, 0, len(s.chats))
	for _, c := range s.chats {
		out = append(out, ChatStat{Chat: c.frame, Items: c.items, Last: c.last})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Chat.Id < out[j].Chat.Id })
	return out
}

// ChatStat is what the file holds of the chat with this id.
func (s *Store) ChatStat(id uint64) (ChatStat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[id]
	if !ok {
		return ChatStat{}, false
	}
	return ChatStat{Chat: c.frame, Items: c.items, Last: c.last}, true
}

// Chat returns the chat with this id.
func (s *Store) Chat(id uint64) (*backuppb.Chat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[id]
	if !ok {
		return nil, false
	}
	return c.frame, true
}

// ChatOf returns the chat with this recipient, if it has one.
func (s *Store) ChatOf(recipient uint64) (*backuppb.Chat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[s.byRecip[recipient]]
	if !ok {
		return nil, false
	}
	return c.frame, true
}

func (s *Store) writable() error {
	switch {
	case s.opts.ReadOnly:
		return errors.New("the folder is open read-only")
	case s.info == nil:
		return errors.New("the folder has no main.jsonl yet")
	case s.rescan:
		// A failed write left the file's end unknown: read it again.
		if len(s.overlay) > 0 {
			return errors.New("main.jsonl has to be read again after a failed write, with changes still queued: restart the sync")
		}
		if s.f != nil {
			s.f.Close()
			s.f = nil
		}
		if err := s.load(); err != nil {
			return err
		}
		s.rescan = false
	}
	return nil
}

// appendLine writes one whole line at the end and returns where it starts.
func (s *Store) appendLine(line string) (int64, error) {
	off := s.size
	if _, err := s.f.WriteString(line + "\n"); err != nil {
		// What was written of it is not a line: take it back. If truncating
		// also fails, force a rescan so s.size stays accurate.
		if s.f.Truncate(off) != nil {
			s.rescan = true
		}
		return 0, err
	}
	if !s.bulk {
		err := s.failAt("append-sync")
		if err == nil {
			err = s.f.Sync()
		}
		if err != nil {
			// The line may or may not be on disk. It was not acknowledged,
			// so it goes; if even that fails, the file is read again
			// before anything else is written, to know where its lines are.
			if s.failAt("append-truncate") != nil || s.f.Truncate(off) != nil {
				s.rescan = true
			}
			return 0, err
		}
	}
	s.size += int64(len(line)) + 1
	return off, nil
}

// ErrUnchanged is what an UpdateItem callback returns to leave the message
// as it is: nothing is queued.
var ErrUnchanged = errors.New("unchanged")

// LineChatSent is the chat and the dateSent of a chat item line (ok is
// false for another line), read without parsing it.
func LineChatSent(line []byte) (chat, sent uint64, ok bool) {
	if !bytes.HasPrefix(line, prefItem) {
		return 0, 0, false
	}
	chat, _, sent, _, err := itemHeader(line)
	if err != nil {
		return 0, 0, false
	}
	return chat, sent, true
}

// Mentions reports, for each needle, whether any line of the file holds
// it. The file is read line by line, never whole.
func (s *Store) Mentions(needles [][]byte) ([]bool, error) {
	found := make([]bool, len(needles))
	if len(needles) == 0 {
		return found, nil
	}
	left := len(needles)
	errDone := errors.New("all needles found")
	err := s.ScanLines(func(line []byte) error {
		for i, n := range needles {
			if !found[i] && bytes.Contains(line, n) {
				found[i] = true
				left--
				if left == 0 {
					return errDone
				}
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errDone) {
		return nil, err
	}
	return found, nil
}

// Bulk runs fn with appends synced to disk once at its end, not one by one.
func (s *Store) Bulk(fn func() error) error {
	s.mu.Lock()
	s.bulk = true
	s.mu.Unlock()
	err := fn()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bulk = false
	if s.f != nil {
		if serr := s.f.Sync(); err == nil {
			err = serr
		}
	}
	s.flushMirrorLocked()
	return err
}

// AddRecipient appends a new recipient under the next free id (r.Id is
// set) and returns the id. A recipient may come this late: the format only
// asks that it precede what refers to it.
func (s *Store) AddRecipient(r *backuppb.Recipient) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return 0, err
	}
	r.Id = s.maxRecip + 1
	return r.Id, s.appendHead(&backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: r}})
}

// appendHead writes a new head frame at the end and indexes it.
func (s *Store) appendHead(f *backuppb.Frame) error {
	line, err := sigjson.Line(f)
	if err != nil {
		return err
	}
	off, err := s.appendLine(line)
	if err != nil {
		return err
	}
	s.indexHead(off, f)
	s.indexDirty = true
	s.signalDirty()
	return nil
}

// AddChat appends a new chat under the next free id (c.Id is set). Its
// recipient must be in the file, and have no chat yet.
func (s *Store) AddChat(c *backuppb.Chat) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return 0, err
	}
	if _, ok := s.recipients[c.RecipientId]; !ok {
		return 0, fmt.Errorf("no recipient %d for a chat", c.RecipientId)
	}
	if id, ok := s.byRecip[c.RecipientId]; ok {
		return 0, fmt.Errorf("recipient %d already has chat %d", c.RecipientId, id)
	}
	c.Id = s.maxChat + 1
	if err := s.appendHead(&backuppb.Frame{Item: &backuppb.Frame_Chat{Chat: c}}); err != nil {
		return 0, err
	}
	if s.bulk {
		s.mirrorAllDirty = true
	} else if err := s.syncMirrorAllLocked(); err != nil {
		s.mirrorAllDirty = true
		s.opts.Logf("updating chat mirrors: %v", err)
	}
	return c.Id, nil
}

// Append adds a message at the end. It reports whether a line was written:
// none is for a message the export's policy leaves out (one with a
// disappearing timer), or one the file has already (the same author and
// sent time: a message delivered twice).
func (s *Store) Append(it *backuppb.ChatItem) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return false, err
	}
	if _, ok := s.chats[it.ChatId]; !ok {
		return false, fmt.Errorf("no chat %d for a message", it.ChatId)
	}
	if _, ok := s.recipients[it.AuthorId]; !ok {
		return false, fmt.Errorf("no recipient %d for a message's author", it.AuthorId)
	}
	keys := keysOf(it)
	if _, dup := s.items[keys[0]]; dup {
		return false, nil
	}
	line, err := sigjson.Line(&backuppb.Frame{Item: &backuppb.Frame_ChatItem{ChatItem: it}})
	if err != nil || line == "" {
		return false, err
	}
	off, err := s.appendLine(line)
	if err != nil {
		return false, err
	}
	s.indexItem(off, uint32(len(line)), it.ChatId, keys)
	s.indexDirty = true
	s.signalDirty()
	s.syncMirrorChatLocked(it.ChatId)
	return true, nil
}

// Has reports whether the file holds the message.
func (s *Store) Has(k ItemKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureItemsLocked()
	_, ok := s.items[k]
	return ok
}

// Item returns the message as it will be once folded.
func (s *Store) Item(k ItemKey) (*backuppb.ChatItem, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureItemsLocked()
	off, ok := s.items[k]
	if !ok {
		return nil, false, nil
	}
	it, _, err := s.itemAt(off)
	return it, err == nil && it != nil, err
}

// itemAt is the chat item whose line starts at off: the queued version if
// one is waiting (nil when it is to be removed), else the file's. It also
// returns the length of the line in the file.
func (s *Store) itemAt(off int64) (*backuppb.ChatItem, int64, error) {
	if c, ok := s.overlay[off]; ok {
		return c.frame.GetChatItem(), c.oldLen, nil
	}
	line, err := s.lineAt(off)
	if err != nil {
		return nil, 0, err
	}
	f, err := sigjson.Parse(line)
	if err != nil {
		return nil, 0, err
	}
	if f.GetChatItem() == nil {
		return nil, 0, fmt.Errorf("the line at byte %d is not a chat item", off)
	}
	return f.GetChatItem(), int64(len(line)) + 1, nil
}

// lineAt reads the line that starts at off, without its newline.
func (s *Store) lineAt(off int64) ([]byte, error) {
	var line []byte
	buf := make([]byte, 4096)
	for {
		n, err := s.f.ReadAt(buf, off+int64(len(line)))
		if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
			return append(line, buf[:i]...), nil
		}
		line = append(line, buf[:n]...)
		if err != nil {
			return nil, fmt.Errorf("reading the line at byte %d: %w", off, err)
		}
		if len(buf) < 1<<20 {
			buf = make([]byte, len(buf)*4)
		}
	}
}

// ScanLines calls fn for every line of the file, in file order, as the
// file has them now (changes still queued are not in it: Flush first). The
// line is fn's only for the call. A folder without a file has no lines.
func (s *Store) ScanLines(fn func(line []byte) error) error {
	// Its own handle: a fold may replace the file meanwhile, and this
	// then reads on in the one it opened.
	f, err := os.Open(s.MainPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = scan(f, func(_ int64, line []byte) error { return fn(line) })
	return err
}

// ScanItems calls fn for every message in the file, as ScanLines does for
// every line. Lines for which pick returns false are skipped without being
// parsed.
func (s *Store) ScanItems(pick func(line []byte) bool, fn func(it *backuppb.ChatItem) error) error {
	return s.ScanLines(func(line []byte) error {
		if !bytes.HasPrefix(line, prefItem) || (pick != nil && !pick(line)) {
			return nil
		}
		fr, err := sigjson.Parse(line)
		if err != nil {
			return err
		}
		return fn(fr.GetChatItem())
	})
}

// VerifyFile runs libsignal's validator over a main.jsonl: nothing returned
// means it is a valid plaintext export.
func VerifyFile(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return sigjson.Validate(f)
}

// Close folds everything queued and closes the folder.
func (s *Store) Close() error {
	var err error
	if !s.opts.ReadOnly {
		err = s.Flush(true)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.opts.ReadOnly && s.indexDirty && len(s.overlay) == 0 {
		s.saveIndexLocked()
	}
	if !s.opts.ReadOnly && s.info != nil {
		s.flushMirrorLocked()
	}
	if s.f != nil {
		s.f.Close()
		s.f = nil
	}
	if s.queue != nil {
		s.queue.Close()
		s.queue = nil
	}
	return err
}

// queued is one line of pending.jsonl: the frame that is to replace a line
// of main.jsonl (or nothing: the line is to go). The line is named by what
// it is, not where: a message by one of its keys, a recipient or chat by
// its id. Applying one twice changes nothing more, so a crash at any point
// of a fold is finished by doing the queue again.
type queued struct {
	Kind   string `json:"t"` // item | recipient | chat | account
	Author uint64 `json:"a,omitempty"`
	Sent   uint64 `json:"s,omitempty"`
	ID     uint64 `json:"id,omitempty"`
	Frame  string `json:"f,omitempty"` // the serialized Frame, base64; "" removes the line
}

// change is a queued record, placed.
type change struct {
	rec    queued
	chat   uint64 // an item's chat
	off    int64  // the line it replaces
	oldLen int64  // that line's length in the file, newline included
	frame  *backuppb.Frame
	at     time.Time
}

func (c *change) head() bool { return c.rec.Kind != "item" }

func encodeFrame(f *backuppb.Frame) (string, error) {
	if f == nil {
		return "", nil
	}
	b, err := proto.Marshal(f)
	return base64.StdEncoding.EncodeToString(b), err
}

func decodeFrame(s string) (*backuppb.Frame, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	f := &backuppb.Frame{}
	return f, proto.Unmarshal(b, f)
}

// enqueue makes a change durable: on disk in the queue before it returns.
func (s *Store) enqueue(rec queued, off, oldLen int64, f *backuppb.Frame) (*change, error) {
	var err error
	if rec.Frame, err = encodeFrame(f); err != nil {
		return nil, err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	if s.queue == nil {
		if s.queue, err = os.OpenFile(s.MetaPath(pendingFile), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err != nil {
			return nil, err
		}
	}
	var qoff int64
	if st, serr := s.queue.Stat(); serr == nil {
		qoff = st.Size()
	}
	if _, err := s.queue.Write(append(line, '\n')); err != nil {
		_ = s.queue.Truncate(qoff)
		return nil, err
	}
	if !s.batch {
		if err := s.queue.Sync(); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	at := now
	if old, ok := s.overlay[off]; ok {
		at = old.at // it has been waiting since then
	}
	c := &change{rec: rec, off: off, oldLen: oldLen, frame: f, at: at}
	s.overlay[off] = c
	s.lastQ = now
	s.signalDirty()
	return c, nil
}

// UpdateItem changes a message: fn gets it as it stands and returns what it
// is to be (nil: the line is removed, as for "delete for me"). The change
// is on disk in the queue when UpdateItem returns, and in main.jsonl a
// moment later. found is false, and fn is not called, when the file has no
// such message.
func (s *Store) UpdateItem(k ItemKey, fn func(it *backuppb.ChatItem) (*backuppb.ChatItem, error)) (found bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return false, err
	}
	found, _, err = s.updateItem(k, fn)
	return found, err
}

// UpdateItems changes these messages as UpdateItem does, with the queue synced
// once for them all. Keys the file does not hold are passed over.
func (s *Store) UpdateItems(keys []ItemKey, fn func(it *backuppb.ChatItem) (*backuppb.ChatItem, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	s.batch = true
	defer func() { s.batch = false }()
	anyChanged := false
	for _, k := range keys {
		_, changed, err := s.updateItem(k, fn)
		if changed {
			anyChanged = true
		}
		if err != nil {
			if anyChanged {
				_ = s.queue.Sync()
			}
			return err
		}
	}
	if anyChanged {
		if err := s.queue.Sync(); err != nil {
			return err
		}
		if !s.bulk {
			s.flushMirrorLocked()
		}
	}
	return nil
}

func (s *Store) updateItem(k ItemKey, fn func(it *backuppb.ChatItem) (*backuppb.ChatItem, error)) (found, changed bool, err error) {
	off, ok := s.items[k]
	if !ok {
		return false, false, nil
	}
	cur, oldLen, err := s.itemAt(off)
	if err != nil {
		return false, false, err
	}
	if cur == nil {
		return false, false, nil // already to be removed
	}
	next, err := fn(proto.Clone(cur).(*backuppb.ChatItem))
	if errors.Is(err, ErrUnchanged) {
		return true, false, nil
	}
	if err != nil {
		return true, false, err
	}
	if next != nil && proto.Equal(next, cur) {
		return true, false, nil // as it stands: nothing to queue, as for a head frame
	}
	oldMirror, oldMirrorOK := s.renderMirrorItemLocked(cur)
	var f *backuppb.Frame
	if next != nil {
		f = &backuppb.Frame{Item: &backuppb.Frame_ChatItem{ChatItem: next}}
	}
	c, err := s.enqueue(queued{Kind: "item", Author: k.Author, Sent: k.Sent}, off, oldLen, f)
	if err != nil {
		return true, false, err
	}
	c.chat = cur.ChatId
	if next != nil {
		for _, key := range keysOf(next) {
			s.items[key] = off
		}
		// An edit is sent anew: the chat's newest message may now be this.
		if e, ok := s.chats[cur.ChatId]; ok && (e.lastOff < 0 || next.DateSent >= e.last) {
			e.last, e.lastOff, e.lastLen = next.DateSent, off, 0
		}
	} else if e, ok := s.chats[cur.ChatId]; ok && e.lastOff == off {
		e.lastOff, e.lastLen = -1, 0
	}
	newMirror, newMirrorOK := s.renderMirrorItemLocked(next)
	if oldMirrorOK != newMirrorOK || oldMirror != newMirror {
		if s.batch || s.bulk {
			s.mirrorDirty[cur.ChatId] = true
		} else {
			s.syncMirrorChatLocked(cur.ChatId)
		}
	}
	return true, true, nil
}

// RemoveItems takes these messages out of the file, as UpdateItem does one
// whose callback returns nil, with the queue synced once for them all: for
// a whole chat deleted at once. It returns the messages as they stood; a
// key the file does not have, or has as removed already, is passed over.
func (s *Store) RemoveItems(keys []ItemKey) ([]*backuppb.ChatItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return nil, err
	}
	s.batch = true
	defer func() { s.batch = false }()
	var gone []*backuppb.ChatItem
	for _, k := range keys {
		off, ok := s.items[k]
		if !ok {
			continue
		}
		cur, oldLen, err := s.itemAt(off)
		if err != nil {
			return gone, err
		}
		if cur == nil {
			continue // removed already
		}
		c, err := s.enqueue(queued{Kind: "item", Author: k.Author, Sent: k.Sent}, off, oldLen, nil)
		if err != nil {
			return gone, err
		}
		c.chat = cur.ChatId
		if e, ok := s.chats[cur.ChatId]; ok && e.lastOff == off {
			e.lastOff, e.lastLen = -1, 0
		}
		s.mirrorDirty[cur.ChatId] = true
		gone = append(gone, cur)
	}
	if len(gone) > 0 {
		if err := s.queue.Sync(); err != nil {
			return gone, err
		}
		if !s.bulk {
			s.flushMirrorLocked()
		}
	}
	return gone, nil
}

// RemoveChat takes a chat's frame out of the file: the store answers
// without it at once (Chats, ChatOf), and the file loses its line at the
// next fold of head frames (Flush(true)). Its messages must be out first
// (RemoveItems): the format has no message without its chat. Its recipient
// stays, as other chats' lines may name it. Its id is never given to
// another chat (chatIDsFile).
func (s *Store) RemoveChat(id uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	e, ok := s.chats[id]
	if !ok {
		return fmt.Errorf("no chat %d", id)
	}
	oldFolder := s.chatFoldersLocked()[id]
	if err := fsutil.WriteFile(s.MetaPath(chatIDsFile), "", 0o600, []byte(strconv.FormatUint(s.maxChat, 10)+"\n")); err != nil {
		return err
	}
	if err := s.queueHead(queued{Kind: "chat", ID: id}, e.off, nil); err != nil {
		return err
	}
	s.forgetChat(id)
	delete(s.mirrorDirty, id)
	if oldFolder != "" {
		if err := s.removeMirrorFolderLocked(oldFolder); err != nil {
			return err
		}
	}
	if s.bulk {
		s.mirrorAllDirty = true
	} else if err := s.syncMirrorAllLocked(); err != nil {
		return err
	}
	return nil
}

// forgetChat takes a chat out of the index.
func (s *Store) forgetChat(id uint64) {
	if e, ok := s.chats[id]; ok && s.byRecip[e.frame.RecipientId] == id {
		delete(s.byRecip, e.frame.RecipientId)
	}
	delete(s.chats, id)
}

// headLen is the length of the head line at off in the file.
func (s *Store) headLen(off int64) (int64, error) {
	if c, ok := s.overlay[off]; ok {
		return c.oldLen, nil
	}
	line, err := s.lineAt(off)
	return int64(len(line)) + 1, err
}

// queueHead queues f in place of the head line at off.
func (s *Store) queueHead(rec queued, off int64, f *backuppb.Frame) error {
	oldLen, err := s.headLen(off)
	if err != nil {
		return err
	}
	_, err = s.enqueue(rec, off, oldLen, f)
	return err
}

// UpdateRecipient changes a recipient's frame. fn gets a copy and reports
// whether it changed it. The store answers with the new frame at once; the
// file shows it within HeadEvery.
func (s *Store) UpdateRecipient(id uint64, fn func(r *backuppb.Recipient) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	e, ok := s.recipients[id]
	if !ok {
		return fmt.Errorf("no recipient %d", id)
	}
	oldName := RecipientName(e.frame)
	next := proto.Clone(e.frame).(*backuppb.Recipient)
	if !fn(next) || proto.Equal(next, e.frame) {
		return nil
	}
	next.Id = id
	f := &backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: next}}
	if err := s.queueHead(queued{Kind: "recipient", ID: id}, e.off, f); err != nil {
		return err
	}
	e.frame = next
	if RecipientName(next) != oldName {
		if s.bulk {
			s.mirrorAllDirty = true
		} else if err := s.syncMirrorAllLocked(); err != nil {
			s.mirrorAllDirty = true
			s.opts.Logf("updating chat mirrors: %v", err)
		}
	}
	return nil
}

// UpdateChat changes a chat's frame, as UpdateRecipient does a recipient's.
func (s *Store) UpdateChat(id uint64, fn func(c *backuppb.Chat) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	e, ok := s.chats[id]
	if !ok {
		return fmt.Errorf("no chat %d", id)
	}
	next := proto.Clone(e.frame).(*backuppb.Chat)
	if !fn(next) || proto.Equal(next, e.frame) {
		return nil
	}
	next.Id, next.RecipientId = id, e.frame.RecipientId
	f := &backuppb.Frame{Item: &backuppb.Frame_Chat{Chat: next}}
	if err := s.queueHead(queued{Kind: "chat", ID: id}, e.off, f); err != nil {
		return err
	}
	e.frame = next
	return nil
}

// UpdateAccount changes the account data frame, likewise.
func (s *Store) UpdateAccount(fn func(a *backuppb.AccountData) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	if s.account == nil {
		return errors.New("the file has no account data")
	}
	next := proto.Clone(s.account).(*backuppb.AccountData)
	if !fn(next) || proto.Equal(next, s.account) {
		return nil
	}
	f := &backuppb.Frame{Item: &backuppb.Frame_Account{Account: next}}
	if err := s.queueHead(queued{Kind: "account"}, s.accountOff, f); err != nil {
		return err
	}
	s.account = next
	return nil
}

// Pending is how many lines of main.jsonl have a change waiting.
func (s *Store) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.overlay)
}
