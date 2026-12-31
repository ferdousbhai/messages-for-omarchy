package tgexport

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
)

// Header is what result.json says of the chat before "messages".
type Header struct {
	// Name is written as null when empty, and not at all for Saved
	// Messages, Replies and Verification Codes.
	Name string
	Type string // one of the Chat* values; null when empty
	ID   int64  // the bare id: PeerID's number

	keep *kept
}

// What closes a result.json after its last message.
const (
	firstSep  = "\n  "
	nextSep   = ",\n  "
	closeTail = "\n ]\n}"
)

// head is the file up to and including the "[" of "messages".
func (h Header) head() []byte {
	e := &enc{k: h.keep}
	switch h.Type {
	case ChatSavedMessages, ChatReplies, ChatVerificationCodes:
	default:
		e.put("name", NameOrNull(h.Name))
	}
	e.put("type", NameOrNull(h.Type))
	e.put("id", Int(h.ID))
	e.put("messages", Array())
	return bytes.TrimSuffix(e.object().AppendJSON(nil, 0), []byte(closeTail))
}

// parseHead reads a head as head writes it, with any keys it does not know.
func parseHead(head []byte) (Header, error) {
	v, err := ParseValue(append(slices.Clone(head), "]}"...), 0)
	if err != nil {
		return Header{}, err
	}
	d := newDec(v, "the chat's header")
	var h Header
	d.name("name", &h.Name)
	d.name("type", &h.Type)
	d.num("id", &h.ID)
	d.get("messages")
	h.keep = d.kept()
	return h, d.err
}

// Chat is one chat's folder. In memory it holds where each message lies in
// result.json, not the messages: they are read from the file when asked
// for.
type Chat struct {
	s    *Store
	info *ChatInfo // Folder, Name and Type change only under mu and s.mu

	mu      sync.Mutex
	loaded  bool
	hdr     Header
	head    []byte // the file up to and including the "[" of "messages"
	tail    []byte // the file after its last message: "\n ]\n}"
	idx     []span // ascending by id and by offset; never changed in place
	ino     uint64 // of the result.json idx describes
	mtimeNS int64  // modification time (unix ns) of the result.json idx describes
	lastRaw []byte // cached raw JSON of idx[len(idx)-1], if already read
	// indexWhole: the index file must be written whole before rows are
	// added to it.
	indexWhole bool
	// gone: the chat was deleted (Store.DeleteChat). Whoever still holds
	// it reads and writes nothing: its folder is not made again.
	gone bool

	media *mediaNames
	given map[string]bool // paths handed out that may have no file yet
}

func (c *Chat) Peer() PeerID { return c.info.Peer }

// Gone reports whether the chat was deleted (Store.DeleteChat).
func (c *Chat) Gone() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gone
}

// Dir is the chat's folder.
func (c *Chat) Dir() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dir()
}

func (c *Chat) dir() string         { return c.s.path(c.info.Folder) }
func (c *Chat) path() string        { return filepath.Join(c.dir(), ResultFile) }
func (c *Chat) mirrorPath() string  { return filepath.Join(c.dir(), MirrorFile) }
func (c *Chat) journalPath() string { return c.s.metaPath(journalDir, string(c.info.Peer)) }

// Len is the number of messages.
func (c *Chat) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.idx)
}

// Bounds is the lowest and highest message id; ok is false for an empty
// chat.
func (c *Chat) Bounds() (first, last int64, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.idx) == 0 {
		return 0, 0, false
	}
	return c.idx[0].id, c.idx[len(c.idx)-1].id, true
}

// Has reports whether the chat holds message id.
func (c *Chat) Has(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.find(id)
	return ok
}

// size is how long result.json is, going by the index.
func (c *Chat) size() int64 {
	end := int64(len(c.head))
	if n := len(c.idx); n > 0 {
		end = c.idx[n-1].end()
	}
	return end + int64(len(c.tail))
}

func (c *Chat) find(id int64) (int, bool) {
	return slices.BinarySearchFunc(c.idx, id, func(s span, id int64) int { return cmp.Compare(s.id, id) })
}

// FileStamp identifies a chat's result.json on disk for disposable cache
// validation.
type FileStamp struct {
	Ino     uint64 `json:"ino"`
	Size    int64  `json:"size"`
	MtimeNS int64  `json:"mtime_ns"`
	Missing bool   `json:"missing,omitempty"`
}

func stampOf(fi os.FileInfo, err error) (FileStamp, error) {
	if errors.Is(err, os.ErrNotExist) {
		return FileStamp{Missing: true}, nil
	}
	if err != nil {
		return FileStamp{}, err
	}
	return FileStamp{Ino: inode(fi), Size: fi.Size(), MtimeNS: fi.ModTime().UnixNano()}, nil
}

// Stamp returns the FileStamp of result.json as last loaded by c.
func (c *Chat) Stamp() FileStamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded || c.ino == 0 {
		return FileStamp{Missing: true}
	}
	return FileStamp{Ino: c.ino, Size: c.size(), MtimeNS: c.mtimeNS}
}

func inode(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

// load brings the chat's index into memory: from .tgcli/index if that still
// describes result.json, else by reading result.json through. A chat with no
// file yet gets an empty one.
func (c *Chat) load() error {
	if c.gone {
		return fmt.Errorf("%s: %w", c.info.Folder, ErrChatGone)
	}
	ro := c.s.opts.ReadOnly
	path := c.path()
	if c.loaded {
		// Still the file the index was made from? Its inode and size say
		// so, cheaply; a write by anything else changes one or the other
		// (and a message that moved without either is caught when read).
		fi, err := os.Stat(path)
		switch {
		case err == nil && inode(fi) == c.ino && fi.Size() == c.size() && fi.ModTime().UnixNano() == c.mtimeNS:
			if !ro && !exists(c.mirrorPath()) {
				return c.writeMirror()
			}
			return nil
		case errors.Is(err, os.ErrNotExist) && ro && c.ino == 0:
			return nil // read-only, and no file yet
		}
		c.distrust()
	}
	c.media = nil
	if !exists(path) {
		_, id, _ := c.info.Peer.split()
		c.hdr = Header{Name: c.info.Name, Type: c.info.Type, ID: id}
		c.head, c.tail, c.idx, c.ino, c.mtimeNS, c.lastRaw = c.hdr.head(), []byte(closeTail), nil, 0, 0, nil
		if ro {
			c.loaded = true
			return nil
		}
		if err := os.MkdirAll(c.dir(), 0o700); err != nil {
			return err
		}
		if err := c.rewrite(nil, nil, nil); err != nil {
			return err
		}
		c.loaded = true
		return nil
	}
	if !ro {
		if err := c.recoverAppend(path); err != nil {
			return err
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	headEnd, idx, lastRaw, behind, err := c.readIndex(f, fi)
	c.indexWhole = behind || err != nil
	if err != nil {
		lastRaw = nil
		if !errors.Is(err, os.ErrNotExist) {
			c.s.opts.Logf("%s: rebuilding the index: %v", c.info.Folder, err)
		}
		// Only as far as the size taken above: a file that grows meanwhile
		// is read again whole on the next load.
		s := newScanner(io.NewSectionReader(f, 0, fi.Size()), 0, fi.Size())
		if headEnd, err = s.header(); err != nil {
			return fmt.Errorf("%s: %w", c.info.Folder, err)
		}
		idx = idx[:0]
		if err := s.messages(false, func(sp span) error { idx = append(idx, sp); return nil }); err != nil {
			return fmt.Errorf("%s: %w", c.info.Folder, err)
		}
	}
	for i := 1; i < len(idx); i++ {
		if idx[i].id <= idx[i-1].id {
			return fmt.Errorf("%s: message %d comes after message %d in %s; an export has them in ascending order of id", c.info.Folder, idx[i].id, idx[i-1].id, ResultFile)
		}
	}
	tailStart := headEnd
	if len(idx) > 0 {
		tailStart = idx[len(idx)-1].end()
	}
	head, tail := make([]byte, headEnd), make([]byte, fi.Size()-tailStart)
	if _, err := f.ReadAt(head, 0); err != nil {
		return err
	}
	if _, err := f.ReadAt(tail, tailStart); err != nil {
		return err
	}
	if c.hdr, err = parseHead(head); err != nil {
		return fmt.Errorf("%s: %w", c.info.Folder, err)
	}
	c.head, c.tail, c.idx, c.ino, c.mtimeNS, c.lastRaw, c.loaded = head, tail, idx, inode(fi), fi.ModTime().UnixNano(), lastRaw, true
	if !ro {
		if c.indexWhole {
			c.saveIndex()
		}
		if c.indexWhole || !exists(c.mirrorPath()) {
			if err := c.writeMirror(); err != nil {
				return err
			}
		}
	}
	return nil
}

// The index file, .tgcli/index/<peer>.tsv: a first line naming the
// result.json it describes (its inode, and where "messages" starts), then
// one line per message: id, offset, length. It is a cache: readIndex trusts
// it only as far as it can check, and anything else is rebuilt from
// result.json.
const indexMagic = "tgexport-index\t1"

func (c *Chat) saveIndex() {
	err := c.s.writeFile(c.s.indexPath(c.info.Peer), func(w *bufio.Writer) error {
		fmt.Fprintf(w, "%s\t%d\t%d\n", indexMagic, c.ino, len(c.head))
		var line []byte
		for _, sp := range c.idx {
			line = appendIndexRow(line[:0], sp)
			if _, err := w.Write(line); err != nil {
				return err
			}
		}
		return nil
	})
	if c.indexWhole = err != nil; err != nil {
		c.s.opts.Logf("%s: the index was not saved: %v", c.info.Folder, err)
	}
}

func appendIndexRow(dst []byte, sp span) []byte {
	dst = strconv.AppendInt(dst, sp.id, 10)
	dst = append(dst, '\t')
	dst = strconv.AppendInt(dst, sp.off, 10)
	dst = append(dst, '\t')
	dst = strconv.AppendInt(dst, sp.n, 10)
	return append(dst, '\n')
}

// readIndex loads the index file and checks it against result.json: same
// file, every row inside it, the first and last message where the rows say,
// and from the last row on nothing but the end of the file, or messages
// appended since (a crash between an append and its index row), which are
// added (behind says so: the index file wants writing again). Any doubt is
// an error, and the caller reads the file through.
func (c *Chat) readIndex(f *os.File, fi os.FileInfo) (headEnd int64, idx []span, lastRaw []byte, behind bool, err error) {
	fail := func(err error) (int64, []span, []byte, bool, error) { return 0, nil, nil, false, err }
	data, err := os.ReadFile(c.s.indexPath(c.info.Peer))
	if err != nil {
		return fail(err)
	}
	first, rest, _ := bytes.Cut(data, []byte("\n"))
	var ino uint64
	if _, err := fmt.Sscanf(string(first), indexMagic+"\t%d\t%d", &ino, &headEnd); err != nil {
		return fail(errors.New("the index has no header"))
	}
	if ino == 0 || ino != inode(fi) {
		return fail(errors.New("the index describes another file"))
	}
	size := fi.Size()
	// An inode can be given again to a new file, so a header that names this
	// file's may still be another's: its start must at least lie inside it.
	if headEnd < 0 || headEnd > size {
		return fail(errors.New("the index starts past the end of the file"))
	}
	idx = make([]span, 0, bytes.Count(rest, []byte("\n"))+1)
	prev := headEnd
	truncated := false
	for len(rest) > 0 {
		line, more, whole := bytes.Cut(rest, []byte("\n"))
		rest = more
		if !whole {
			truncated = true
			break // a row cut short by a crash; the message is found below
		}
		var sp span
		a, b, ok1 := bytes.Cut(line, []byte("\t"))
		o, n, ok2 := bytes.Cut(b, []byte("\t"))
		var p1, p2, p3 bool
		sp.id, p1 = parseASCIIInt64(a)
		sp.off, p2 = parseASCIIInt64(o)
		sp.n, p3 = parseASCIIInt64(n)
		if !ok1 || !ok2 || !p1 || !p2 || !p3 || sp.off < prev || sp.n < 2 || sp.end() > size {
			return fail(errors.New("the index has a row that cannot be right"))
		}
		prev = sp.end()
		idx = append(idx, sp)
	}
	known := len(idx)
	for _, i := range []int{0, known - 1} {
		if i >= 0 && i < known {
			raw, err := readSpan(f, idx[i], nil)
			if err != nil {
				return fail(err)
			}
			if i == known-1 {
				lastRaw = raw
			}
		}
	}
	s := newScanner(io.NewSectionReader(f, prev, size-prev), prev, size-prev)
	if err := s.messages(known > 0, func(sp span) error { idx = append(idx, sp); return nil }); err != nil {
		return fail(err)
	}
	if len(idx) != known {
		lastRaw = nil
	}
	return headEnd, idx, lastRaw, len(idx) != known || truncated, nil
}

var errStaleIndex = errors.New("the index no longer matches " + ResultFile)

// readSpan reads one message, checking that the index still points at it.
func readSpan(f io.ReaderAt, sp span, buf []byte) ([]byte, error) {
	buf = slices.Grow(buf[:0], int(sp.n))[:sp.n]
	if _, err := f.ReadAt(buf, sp.off); err != nil {
		return nil, err
	}
	if buf[0] != '{' || buf[len(buf)-1] != '}' {
		return nil, errStaleIndex
	}
	if id, err := messageID(buf); err != nil || id != sp.id {
		return nil, errStaleIndex
	}
	return buf, nil
}

// distrust drops what is in memory and the index file, so the next use
// reads result.json through: for when the two are found to disagree
// (something else changed the file).
func (c *Chat) distrust() {
	c.loaded = false
	c.mtimeNS = 0
	c.lastRaw = nil
	if !c.s.opts.ReadOnly {
		os.Remove(c.s.indexPath(c.info.Peer))
	}
}

// Raw is message id as result.json has it, from "{" to "}".
func (c *Chat) Raw(id int64) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for attempt := 0; ; attempt++ {
		if err := c.load(); err != nil {
			return nil, err
		}
		i, ok := c.find(id)
		if !ok {
			return nil, fmt.Errorf("message %d: %w", id, ErrNotFound)
		}
		f, err := os.Open(c.path())
		if err != nil {
			return nil, err
		}
		raw, err := readSpan(f, c.idx[i], nil)
		f.Close()
		if errors.Is(err, errStaleIndex) && attempt == 0 {
			c.distrust()
			continue
		}
		return raw, err
	}
}

// Message is message id, or ErrNotFound.
func (c *Chat) Message(id int64) (*Message, error) {
	raw, err := c.Raw(id)
	if err != nil {
		return nil, err
	}
	return DecodeMessage(raw, c.s.opts.Location)
}

// LastMessage returns the chat's newest message, reusing bytes already read
// during load when available to avoid reopening result.json.
func (c *Chat) LastMessage() (*Message, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for attempt := 0; ; attempt++ {
		if err := c.load(); err != nil {
			return nil, false, err
		}
		if len(c.idx) == 0 {
			return nil, false, nil
		}
		raw := c.lastRaw
		if len(raw) == 0 {
			f, err := os.Open(c.path())
			if err != nil {
				return nil, false, err
			}
			raw, err = readSpan(f, c.idx[len(c.idx)-1], nil)
			f.Close()
			if errors.Is(err, errStaleIndex) && attempt == 0 {
				c.distrust()
				continue
			}
			if err != nil {
				return nil, false, err
			}
			c.lastRaw = raw
		}
		m, err := DecodeMessage(raw, c.s.opts.Location)
		return m, err == nil, err
	}
}

// RawMessages walks the chat's messages in ascending order of id, each as
// result.json has it. The bytes are good until the next step. The walk sees
// the chat as it was when it began, whatever is written meanwhile.
func (c *Chat) RawMessages() iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		idx, f, err := c.snapshot()
		if err != nil {
			yield(nil, err)
			return
		}
		if f == nil {
			return
		}
		defer f.Close()
		for buf, err := range walk(f, idx) {
			if err == nil && (buf[0] != '{' || buf[len(buf)-1] != '}') {
				err = errStaleIndex
			}
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(buf, nil) {
				return
			}
		}
	}
}

// snapshot is the chat's index as it is now, with result.json open to read
// what it points at: no file for a chat without messages.
func (c *Chat) snapshot() ([]span, *os.File, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.load(); err != nil || len(c.idx) == 0 {
		return nil, nil, err
	}
	f, err := os.Open(c.path())
	return c.idx, f, err
}

// walk reads from f what idx points at, which is not empty, in its order:
// one message a step, its bytes good until the next.
func walk(f *os.File, idx []span) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		at := idx[0].off
		r := bufio.NewReaderSize(io.NewSectionReader(f, at, idx[len(idx)-1].end()-at), 256<<10)
		var buf []byte
		for _, sp := range idx {
			if _, err := r.Discard(int(sp.off - at)); err != nil {
				yield(nil, err)
				return
			}
			buf = slices.Grow(buf[:0], int(sp.n))[:sp.n]
			if _, err := io.ReadFull(r, buf); err != nil {
				yield(nil, err)
				return
			}
			at = sp.end()
			if !yield(buf, nil) {
				return
			}
		}
	}
}

// RawMessagesNewestFirst is RawMessages from the other end: descending
// order of id, which in a chat is newest first. It reads the file a
// megabyte at a time from its end, so a walk that stops early has read
// only that much.
func (c *Chat) RawMessagesNewestFirst() iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		idx, f, err := c.snapshot()
		if err != nil {
			yield(nil, err)
			return
		}
		if f == nil {
			return
		}
		defer f.Close()
		const chunk = 1 << 20
		var buf []byte
		for hi := len(idx); hi > 0; {
			// The messages [lo, hi) are read at once: as many as fit a
			// chunk, and one at least.
			end, lo := idx[hi-1].end(), hi-1
			for lo > 0 && end-idx[lo-1].off <= chunk {
				lo--
			}
			start := idx[lo].off
			buf = slices.Grow(buf[:0], int(end-start))[:end-start]
			if _, err := f.ReadAt(buf, start); err != nil {
				yield(nil, err)
				return
			}
			for i := hi - 1; i >= lo; i-- {
				raw := buf[idx[i].off-start : idx[i].end()-start]
				if len(raw) == 0 || raw[0] != '{' || raw[len(raw)-1] != '}' {
					yield(nil, errStaleIndex)
					return
				}
				if !yield(raw, nil) {
					return
				}
			}
			hi = lo
		}
	}
}

// Messages walks the chat's messages in ascending order of id. A message
// that cannot be read into a Message (see DecodeMessage) comes as an error,
// and the walk goes on.
func (c *Chat) Messages() iter.Seq2[*Message, error] {
	return func(yield func(*Message, error) bool) {
		for raw, err := range c.RawMessages() {
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(DecodeMessage(raw, c.s.opts.Location)) {
				return
			}
		}
	}
}

// encoded is a message ready to be written.
type encoded struct {
	id     int64
	raw    []byte
	mirror string
	hasMir bool
}

func (c *Chat) encode(ms []*Message) []encoded {
	out := make([]encoded, 0, len(ms))
	for _, m := range ms {
		line, ok := formatMirrorMessage(m, c.hdr.Name, c.s.opts.Location)
		out = append(out, encoded{
			id:     m.ID,
			raw:    m.Encode(c.s.opts.Location),
			mirror: line,
			hasMir: ok,
		})
	}
	// Ascending, the last of any id given twice.
	slices.SortStableFunc(out, func(a, b encoded) int { return cmp.Compare(a.id, b.id) })
	keep := out[:0]
	for i, e := range out {
		if i+1 < len(out) && out[i+1].id == e.id {
			continue
		}
		keep = append(keep, e)
	}
	return keep
}

func (c *Chat) writable() error {
	if c.s.opts.ReadOnly {
		return ErrReadOnly
	}
	return c.load()
}

// Change writes several changes at once, at the cost of one. The messages
// of put are added, each to its place by id, one whose id the chat already
// holds replacing that one; those of remove are taken out, as a delete in
// Telegram does (an id in both is taken out). Messages all newer than the
// chat's last are appended, which costs the same however long the chat is
// (see append); anything else rewrites the file once. It returns the
// removed ids that were there.
func (c *Chat) Change(put []*Message, remove []int64) ([]int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.writable(); err != nil {
		return nil, err
	}
	gone := map[int64]bool{}
	var removed []int64
	for _, id := range remove {
		if _, ok := c.find(id); ok && !gone[id] {
			removed = append(removed, id)
		}
		gone[id] = true
	}
	enc := slices.DeleteFunc(c.encode(put), func(e encoded) bool { return gone[e.id] })
	switch {
	case len(enc) == 0 && len(removed) == 0:
		return nil, nil
	case len(removed) == 0 && (len(c.idx) == 0 || enc[0].id > c.idx[len(c.idx)-1].id):
		return nil, c.append(enc)
	}
	return removed, c.rewrite(nil, enc, gone)
}

// IDsBelow lists up to n ids of saved messages lower than before, highest
// first.
func (c *Chat) IDsBelow(before int64, n int) []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	i, _ := c.find(before)
	var out []int64
	for i--; i >= 0 && len(out) < n; i-- {
		out = append(out, c.idx[i].id)
	}
	return out
}

// Rename changes the chat's "name". Messages are not touched: Telegram
// Desktop fills "from" and "actor" with the name each sender has at export
// time, so in a real export made after a channel was renamed its own posts
// carry the new name; here they keep the name they were written with.
// The folder stays where it is.
func (c *Chat) Rename(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.writable(); err != nil {
		return err
	}
	if name == c.hdr.Name && name == c.info.Name {
		return nil
	}
	hdr := c.hdr
	hdr.Name = name
	if err := c.rewrite(&hdr, nil, nil); err != nil {
		return err
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.info.Name = name
	return c.s.saveMetaLocked()
}

// rewrite writes result.json anew: with hdr for a header if given, the
// messages of put added or replaced, those of del left out. Unchanged
// messages are copied from the old file byte for byte, in runs, without
// being parsed or held in memory. The new file is complete and synced under
// a temporary name before it takes the old one's place, so a crash leaves
// one or the other, whole.
func (c *Chat) rewrite(hdr *Header, put []encoded, del map[int64]bool) error {
	head := c.head
	if hdr != nil {
		head = hdr.head()
	}
	var src *os.File
	if len(c.idx) > 0 {
		var err error
		if src, err = os.Open(c.path()); err != nil {
			return err
		}
		defer src.Close()
	}
	idx := make([]span, 0, len(c.idx)+len(put))
	err := c.s.writeFile(c.path(), func(w *bufio.Writer) error {
		idx = idx[:0]
		if _, err := w.Write(head); err != nil {
			return err
		}
		pos := int64(len(head))
		sep := func() {
			s := nextSep
			if len(idx) == 0 {
				s = firstSep
			}
			w.WriteString(s)
			pos += int64(len(s))
		}
		// copyRun copies the old messages [i, j), which follow each other in
		// the old file and stay as they are, with what separates them.
		copyRun := func(i, j int) error {
			if i >= j {
				return nil
			}
			from, to := c.idx[i].off, c.idx[j-1].end()
			var edge [1]byte
			for at, want := range map[int64]byte{from: '{', to - 1: '}'} {
				if _, err := src.ReadAt(edge[:], at); err != nil {
					return err
				}
				if edge[0] != want {
					return errStaleIndex
				}
			}
			sep()
			if _, err := io.Copy(w, io.NewSectionReader(src, from, to-from)); err != nil {
				return err
			}
			for _, sp := range c.idx[i:j] {
				idx = append(idx, span{sp.id, sp.off - from + pos, sp.n})
			}
			pos += to - from
			return nil
		}
		i, k, run := 0, 0, 0
		for i < len(c.idx) || k < len(put) {
			switch {
			case k < len(put) && (i == len(c.idx) || put[k].id <= c.idx[i].id):
				if err := copyRun(run, i); err != nil {
					return err
				}
				sep()
				w.Write(put[k].raw)
				idx = append(idx, span{put[k].id, pos, int64(len(put[k].raw))})
				pos += int64(len(put[k].raw))
				if i < len(c.idx) && c.idx[i].id == put[k].id {
					i++
				}
				k++
				run = i
			case del[c.idx[i].id]:
				if err := copyRun(run, i); err != nil {
					return err
				}
				i++
				run = i
			default:
				i++
			}
		}
		if err := copyRun(run, i); err != nil {
			return err
		}
		_, err := w.Write(c.tail)
		return err
	})
	if errors.Is(err, errStaleIndex) {
		c.distrust()
	}
	if err != nil {
		return err
	}
	fi, err := os.Stat(c.path())
	if err != nil {
		c.distrust()
		return err
	}
	c.idx, c.head, c.ino, c.mtimeNS, c.lastRaw = idx, head, inode(fi), fi.ModTime().UnixNano(), nil
	if hdr != nil {
		c.hdr = *hdr
	}
	if c.media != nil {
		changed := map[int64]bool{}
		for id := range del {
			changed[id] = true
		}
		for _, e := range put {
			changed[e.id] = true
		}
		c.forgetRefs(changed)
		for _, e := range put {
			c.noteRefs(e.id, e.raw)
		}
	}
	c.saveIndex()
	return c.writeMirror()
}

// An append larger than this (a long page of history onto a chat that had
// only older messages), or onto a file with much after "messages", is not
// worth writing twice; the file is rewritten instead.
const maxJournal = 1 << 20

// append adds messages, all newer than the chat's last, without rewriting
// the file: it overwrites the few bytes that close it ("\n ]\n}") with the
// new messages and the same bytes again, in one write, then syncs.
//
// Overwriting in place cannot be atomic, so what is about to be overwritten
// and what is about to be written are first saved, synced, in a journal
// (.tgcli/journal). If the process or the power dies mid-write, the next
// load finds result.json holding part of each after the journal's offset,
// puts the old bytes back and cuts the file there: the chat is as it was
// before the append (see recoverAppend). Everything before the journal's
// offset is never written to. The one window left: between such a crash and
// the next load, result.json itself is not valid JSON for another program
// reading it.
func (c *Chat) append(put []encoded) error {
	off := c.size() - int64(len(c.tail))
	var data []byte
	added := make([]span, 0, len(put))
	for i, e := range put {
		sep := nextSep
		if len(c.idx) == 0 && i == 0 {
			sep = firstSep
		}
		data = append(data, sep...)
		added = append(added, span{e.id, off + int64(len(data)), int64(len(e.raw))})
		data = append(data, e.raw...)
	}
	data = append(data, c.tail...)
	if len(data) > maxJournal {
		return c.rewrite(nil, put, nil)
	}

	f, err := os.OpenFile(c.path(), os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := c.writeJournal(journal{Ino: c.ino, Off: off, Tail: c.tail, Data: data}); err != nil {
		return err
	}
	write := func(f *os.File, data []byte, off int64) error {
		if _, err := f.WriteAt(data, off); err != nil {
			return err
		}
		return f.Sync()
	}
	if c.s.crashAppend != nil {
		write = c.s.crashAppend
	}
	if err := write(f, data, off); err != nil {
		// Put the file back as it was. Whether or not that works, the
		// journal still says how, and the next load does it again.
		c.loaded = false
		if !errors.Is(err, errCrash) {
			if _, werr := f.WriteAt(c.tail, off); werr == nil {
				if f.Truncate(off+int64(len(c.tail))) == nil && f.Sync() == nil {
					c.loaded = true
				}
			}
		}
		return err
	}
	c.idx = append(c.idx, added...)
	c.lastRaw = slices.Clone(put[len(put)-1].raw)
	if fi, err := f.Stat(); err == nil {
		c.mtimeNS = fi.ModTime().UnixNano()
	}
	if c.media != nil {
		for _, e := range put {
			c.noteRefs(e.id, e.raw)
		}
	}
	if c.indexWhole {
		c.saveIndex()
		return c.appendMirror(put)
	}
	// The index row is not synced: without it the next load finds the
	// message by reading on from the last row it has.
	var rows []byte
	for _, sp := range added {
		rows = appendIndexRow(rows, sp)
	}
	xf, err := os.OpenFile(c.s.indexPath(c.info.Peer), os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		_, err = xf.Write(rows)
		xf.Close()
	}
	c.indexWhole = err != nil
	return c.appendMirror(put)
}

// errCrash, from the test's stand-in for the write, means the process died
// there: nothing after it runs.
var errCrash = errors.New("simulated crash")
