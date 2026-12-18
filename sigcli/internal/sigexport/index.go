package sigexport

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"sort"
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigjson"
)

const (
	indexFile     = "index"
	indexMagic    = "SIGIDX01"
	indexMagicEnd = "XDI1"
	// Fixed header layout:
	//   8  magic ("SIGIDX01")
	//   8  mainIno (uint64)
	//   8  mainSize (int64)
	//   8  mainMtimeNS (int64)
	//   8  selfID (uint64)
	//   8  maxRecip (uint64)
	//   8  maxChat (uint64)
	//   8  accountOff (int64)
	//   8  spansOff (int64)
	//   8  keysOff (int64)
	indexHeaderBytes = 80
	indexFooterBytes = 12 // totalSize (int64) + magicEnd (4B)
	spanRecordBytes  = 20 // origSent (uint64) + off (int64) + length (uint32)
	keyRecordBytes   = 24 // author (uint64) + sent (uint64) + off (int64)
)

// itemSpan records the byte location and sort timestamp (OrigSent) of one
// chatItem line in main.jsonl.
type itemSpan struct {
	origSent uint64
	off      int64
	length   uint32
}

func fileIno(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

func sortSpans(spans []itemSpan) {
	slices.SortFunc(spans, func(a, b itemSpan) int {
		if c := cmp.Compare(a.origSent, b.origSent); c != 0 {
			return c
		}
		return cmp.Compare(a.off, b.off)
	})
}

func (c *chatEntry) ensureSorted() {
	if c.spansDirty {
		sortSpans(c.spans)
		c.spansDirty = false
	}
}

// loadIndex tries to populate s from .sigcli/index if it matches f's
// (ino, size, mtime_ns). In ReadOnly mode only Section 0 (account, recipients,
// chats metadata) is loaded; per-chat spans and item keys stay lazy on disk.
func (s *Store) loadIndex(f *os.File, fi os.FileInfo) bool {
	idxPath := s.MetaPath(indexFile)
	xf, err := os.Open(idxPath)
	if err != nil {
		return false
	}
	defer xf.Close()
	xfi, err := xf.Stat()
	if err != nil || xfi.Size() < indexHeaderBytes+indexFooterBytes {
		return false
	}
	idxSize := xfi.Size()

	var foot [indexFooterBytes]byte
	if _, err := xf.ReadAt(foot[:], idxSize-indexFooterBytes); err != nil {
		return false
	}
	if int64(binary.LittleEndian.Uint64(foot[0:8])) != idxSize || string(foot[8:12]) != indexMagicEnd {
		return false
	}

	var hdr [indexHeaderBytes]byte
	if _, err := xf.ReadAt(hdr[:], 0); err != nil {
		return false
	}
	if string(hdr[0:8]) != indexMagic {
		return false
	}
	mainIno := binary.LittleEndian.Uint64(hdr[8:16])
	mainSize := int64(binary.LittleEndian.Uint64(hdr[16:24]))
	mainMtimeNS := int64(binary.LittleEndian.Uint64(hdr[24:32]))
	if mainIno == 0 || mainIno != fileIno(fi) || mainSize != fi.Size() || mainMtimeNS != fi.ModTime().UnixNano() {
		return false
	}
	selfID := binary.LittleEndian.Uint64(hdr[32:40])
	maxRecip := binary.LittleEndian.Uint64(hdr[40:48])
	maxChat := binary.LittleEndian.Uint64(hdr[48:56])
	accountOff := int64(binary.LittleEndian.Uint64(hdr[56:64]))
	spansOff := int64(binary.LittleEndian.Uint64(hdr[64:72]))
	keysOff := int64(binary.LittleEndian.Uint64(hdr[72:80]))
	if spansOff < indexHeaderBytes || keysOff < spansOff || keysOff > idxSize-indexFooterBytes {
		return false
	}

	// Quick spot-check that main.jsonl still begins with a JSON object.
	if mainSize > 0 {
		var first [1]byte
		if _, err := f.ReadAt(first[:], 0); err != nil || first[0] != '{' {
			return false
		}
	}

	sec0Len := spansOff - indexHeaderBytes
	sec0 := make([]byte, sec0Len)
	if _, err := xf.ReadAt(sec0, indexHeaderBytes); err != nil {
		return false
	}
	r := sec0
	readU32 := func() (uint32, bool) {
		if len(r) < 4 {
			return 0, false
		}
		v := binary.LittleEndian.Uint32(r[:4])
		r = r[4:]
		return v, true
	}
	readU64 := func() (uint64, bool) {
		if len(r) < 8 {
			return 0, false
		}
		v := binary.LittleEndian.Uint64(r[:8])
		r = r[8:]
		return v, true
	}
	readBytes := func() ([]byte, bool) {
		n, ok := readU32()
		if !ok || int64(n) > int64(len(r)) {
			return nil, false
		}
		b := r[:n]
		r = r[n:]
		return b, true
	}

	infoBytes, ok := readBytes()
	if !ok || len(infoBytes) == 0 {
		return false
	}
	info := &backuppb.BackupInfo{}
	if err := proto.Unmarshal(infoBytes, info); err != nil {
		return false
	}
	acctBytes, ok := readBytes()
	if !ok {
		return false
	}
	var acct *backuppb.AccountData
	if len(acctBytes) > 0 {
		acct = &backuppb.AccountData{}
		if err := proto.Unmarshal(acctBytes, acct); err != nil {
			return false
		}
	}

	numRecips, ok := readU32()
	if !ok {
		return false
	}
	recipients := make(map[uint64]*recipientEntry, numRecips)
	for range numRecips {
		offU, ok := readU64()
		if !ok {
			return false
		}
		pb, ok := readBytes()
		if !ok {
			return false
		}
		rec := &backuppb.Recipient{}
		if err := proto.Unmarshal(pb, rec); err != nil {
			return false
		}
		recipients[rec.Id] = &recipientEntry{frame: rec, off: int64(offU)}
	}

	numChats, ok := readU32()
	if !ok {
		return false
	}
	chats := make(map[uint64]*chatEntry, numChats)
	byRecip := make(map[uint64]uint64, numChats)
	chatOrder := make([]*chatEntry, 0, numChats)
	for range numChats {
		offU, ok1 := readU64()
		items, ok2 := readU32()
		last, ok3 := readU64()
		lastOffU, ok4 := readU64()
		lastLen, ok5 := readU32()
		spansRel, ok6 := readU64()
		spansCount, ok7 := readU32()
		pb, ok8 := readBytes()
		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 || !ok8 {
			return false
		}
		ch := &backuppb.Chat{}
		if err := proto.Unmarshal(pb, ch); err != nil {
			return false
		}
		spansPos := spansOff + int64(spansRel)
		spansEnd := spansPos + int64(spansCount)*spanRecordBytes
		if spansPos < spansOff || spansEnd > keysOff {
			return false
		}
		ce := &chatEntry{
			frame:         ch,
			off:           int64(offU),
			items:         int(items),
			last:          last,
			lastOff:       int64(lastOffU),
			lastLen:       lastLen,
			idxSpansPos:   spansPos,
			idxSpansCount: spansCount,
		}
		chats[ch.Id] = ce
		byRecip[ch.RecipientId] = ch.Id
		chatOrder = append(chatOrder, ce)
	}
	if len(r) != 0 {
		return false
	}

	s.info = info
	s.account, s.accountOff = acct, accountOff
	s.recipients = recipients
	s.chats = chats
	s.byRecip = byRecip
	s.selfID, s.maxRecip, s.maxChat = selfID, maxRecip, maxChat
	s.size = mainSize
	s.mainIno, s.mainMtimeNS = mainIno, mainMtimeNS
	s.idxIno, s.idxSize, s.idxKeysOff = fileIno(xfi), idxSize, keysOff
	s.itemsLoaded = false
	s.indexDirty = false

	if !s.opts.ReadOnly {
		// Read-write stores (sync) need all spans and item keys in memory.
		if keysOff > spansOff {
			sec1 := make([]byte, keysOff-spansOff)
			if _, err := xf.ReadAt(sec1, spansOff); err != nil {
				s.reset()
				return false
			}
			for _, ce := range chatOrder {
				if ce.idxSpansCount == 0 {
					continue
				}
				rel := ce.idxSpansPos - spansOff
				ce.spans = decodeSpans(sec1[rel : rel+int64(ce.idxSpansCount)*spanRecordBytes])
			}
		}
		if !s.readKeysFromFileLocked(xf, idxSize) {
			s.reset()
			return false
		}
		s.itemsLoaded = true
	}
	return true
}

func decodeSpans(b []byte) []itemSpan {
	n := len(b) / spanRecordBytes
	out := make([]itemSpan, n)
	for i := range n {
		p := b[i*spanRecordBytes:]
		out[i] = itemSpan{
			origSent: binary.LittleEndian.Uint64(p[0:8]),
			off:      int64(binary.LittleEndian.Uint64(p[8:16])),
			length:   binary.LittleEndian.Uint32(p[16:20]),
		}
	}
	return out
}

func (s *Store) readKeysFromFileLocked(xf *os.File, idxSize int64) bool {
	sec2Len := idxSize - indexFooterBytes - s.idxKeysOff
	if sec2Len < 4 {
		return false
	}
	sec2 := make([]byte, sec2Len)
	if _, err := xf.ReadAt(sec2, s.idxKeysOff); err != nil {
		return false
	}
	numKeys := binary.LittleEndian.Uint32(sec2[0:4])
	if int64(numKeys)*keyRecordBytes != sec2Len-4 {
		return false
	}
	items := make(map[ItemKey]int64, numKeys)
	p := sec2[4:]
	for range numKeys {
		author := binary.LittleEndian.Uint64(p[0:8])
		sent := binary.LittleEndian.Uint64(p[8:16])
		off := int64(binary.LittleEndian.Uint64(p[16:24]))
		items[ItemKey{Author: author, Sent: sent}] = off
		p = p[keyRecordBytes:]
	}
	s.items = items
	return true
}

// ensureItemsLocked lazily loads s.items for a ReadOnly store that opened from
// .sigcli/index, falling back to scanning s.f if the index is gone.
func (s *Store) ensureItemsLocked() {
	if s.itemsLoaded || s.f == nil {
		return
	}
	if s.idxIno != 0 {
		if xf, err := os.Open(s.MetaPath(indexFile)); err == nil {
			fi, serr := xf.Stat()
			ok := serr == nil && fileIno(fi) == s.idxIno && fi.Size() == s.idxSize && s.readKeysFromFileLocked(xf, fi.Size())
			xf.Close()
			if ok {
				s.itemsLoaded = true
				return
			}
		}
	}
	s.items = map[ItemKey]int64{}
	_, _ = scan(s.f, func(off int64, line []byte) error {
		if !bytes.HasPrefix(line, prefItem) {
			return nil
		}
		_, keys, err := itemKeys(line)
		if err != nil {
			return nil
		}
		for _, k := range keys {
			s.items[k] = off
		}
		return nil
	})
	s.itemsLoaded = true
}

// ensureChatSpansLocked ensures c.spans is populated and sorted, reading only
// this chat's slice from .sigcli/index when opened lazily in ReadOnly mode.
func (s *Store) ensureChatSpansLocked(chat uint64, c *chatEntry) ([]itemSpan, error) {
	if c.spans != nil {
		c.ensureSorted()
		return c.spans, nil
	}
	if c.items == 0 && c.idxSpansCount == 0 {
		return nil, nil
	}
	if s.idxIno != 0 && c.idxSpansCount > 0 {
		if xf, err := os.Open(s.MetaPath(indexFile)); err == nil {
			fi, serr := xf.Stat()
			if serr == nil && fileIno(fi) == s.idxIno && fi.Size() == s.idxSize {
				buf := make([]byte, int64(c.idxSpansCount)*spanRecordBytes)
				_, rerr := xf.ReadAt(buf, c.idxSpansPos)
				xf.Close()
				if rerr == nil {
					c.spans = decodeSpans(buf)
					return c.spans, nil
				}
			} else {
				xf.Close()
			}
		}
	}
	// Fallback: scan s.f for this chat's lines.
	if s.f == nil {
		return nil, nil
	}
	var spans []itemSpan
	_, err := scan(s.f, func(off int64, line []byte) error {
		if !bytes.HasPrefix(line, prefItem) {
			return nil
		}
		ch, keys, err := itemKeys(line)
		if err != nil || ch != chat || len(keys) == 0 {
			return nil
		}
		orig := keys[0].Sent
		if len(keys) > 1 {
			orig = keys[1].Sent
		}
		spans = append(spans, itemSpan{origSent: orig, off: off, length: uint32(len(line))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortSpans(spans)
	c.spans = spans
	return c.spans, nil
}

// saveIndexLocked writes the disposable .sigcli/index file atomically without
// fsyncing. Never fails the caller and skips when main.jsonl has unfolded
// overlays or a different size on disk.
func (s *Store) saveIndexLocked() {
	if s.f == nil || s.info == nil || s.rescan || len(s.overlay) > 0 || !s.itemsLoaded {
		return
	}
	meta := s.MetaPath("")
	if fi, err := os.Stat(meta); err != nil || !fi.IsDir() {
		return
	}
	fi, err := s.f.Stat()
	if err != nil || fi.Size() != s.size {
		return
	}
	ino := fileIno(fi)
	if ino == 0 {
		return
	}

	var sec0 bytes.Buffer
	sec0.Grow(indexHeaderBytes + len(s.recipients)*64 + len(s.chats)*64)
	sec0.Write(make([]byte, indexHeaderBytes)) // patched below

	writeU32 := func(v uint32) {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], v)
		sec0.Write(b[:])
	}
	writeU64 := func(v uint64) {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], v)
		sec0.Write(b[:])
	}
	writeBytes := func(b []byte) {
		writeU32(uint32(len(b)))
		sec0.Write(b)
	}

	infoBytes, err := proto.Marshal(s.info)
	if err != nil {
		return
	}
	writeBytes(infoBytes)
	if s.account != nil {
		acctBytes, err := proto.Marshal(s.account)
		if err != nil {
			return
		}
		writeBytes(acctBytes)
	} else {
		writeU32(0)
	}

	recipIDs := make([]uint64, 0, len(s.recipients))
	for id := range s.recipients {
		recipIDs = append(recipIDs, id)
	}
	sort.Slice(recipIDs, func(i, j int) bool { return recipIDs[i] < recipIDs[j] })
	writeU32(uint32(len(recipIDs)))
	for _, id := range recipIDs {
		re := s.recipients[id]
		pb, err := proto.Marshal(re.frame)
		if err != nil {
			return
		}
		writeU64(uint64(re.off))
		writeBytes(pb)
	}

	chatIDs := make([]uint64, 0, len(s.chats))
	for id := range s.chats {
		chatIDs = append(chatIDs, id)
	}
	sort.Slice(chatIDs, func(i, j int) bool { return chatIDs[i] < chatIDs[j] })
	writeU32(uint32(len(chatIDs)))
	var spansRel uint64
	for _, id := range chatIDs {
		ce := s.chats[id]
		ce.ensureSorted()
		pb, err := proto.Marshal(ce.frame)
		if err != nil {
			return
		}
		writeU64(uint64(ce.off))
		writeU32(uint32(ce.items))
		writeU64(ce.last)
		writeU64(uint64(ce.lastOff))
		writeU32(ce.lastLen)
		writeU64(spansRel)
		writeU32(uint32(len(ce.spans)))
		writeBytes(pb)
		spansRel += uint64(len(ce.spans)) * spanRecordBytes
	}

	spansOff := int64(sec0.Len())
	keysOff := spansOff + int64(spansRel)
	totalSize := keysOff + 4 + int64(len(s.items))*keyRecordBytes + indexFooterBytes

	hdr := sec0.Bytes()[:indexHeaderBytes]
	copy(hdr[0:8], indexMagic)
	binary.LittleEndian.PutUint64(hdr[8:16], ino)
	binary.LittleEndian.PutUint64(hdr[16:24], uint64(s.size))
	binary.LittleEndian.PutUint64(hdr[24:32], uint64(fi.ModTime().UnixNano()))
	binary.LittleEndian.PutUint64(hdr[32:40], s.selfID)
	binary.LittleEndian.PutUint64(hdr[40:48], s.maxRecip)
	binary.LittleEndian.PutUint64(hdr[48:56], s.maxChat)
	binary.LittleEndian.PutUint64(hdr[56:64], uint64(s.accountOff))
	binary.LittleEndian.PutUint64(hdr[64:72], uint64(spansOff))
	binary.LittleEndian.PutUint64(hdr[72:80], uint64(keysOff))

	err = fsutil.WriteCache(s.MetaPath(indexFile), meta, 0o600, func(w *bufio.Writer) error {
		if _, err := w.Write(sec0.Bytes()); err != nil {
			return err
		}
		var sb [spanRecordBytes]byte
		for _, id := range chatIDs {
			for _, sp := range s.chats[id].spans {
				binary.LittleEndian.PutUint64(sb[0:8], sp.origSent)
				binary.LittleEndian.PutUint64(sb[8:16], uint64(sp.off))
				binary.LittleEndian.PutUint32(sb[16:20], sp.length)
				if _, err := w.Write(sb[:]); err != nil {
					return err
				}
			}
		}
		var kb [keyRecordBytes]byte
		binary.LittleEndian.PutUint32(kb[0:4], uint32(len(s.items)))
		if _, err := w.Write(kb[0:4]); err != nil {
			return err
		}
		for k, off := range s.items {
			binary.LittleEndian.PutUint64(kb[0:8], k.Author)
			binary.LittleEndian.PutUint64(kb[8:16], k.Sent)
			binary.LittleEndian.PutUint64(kb[16:24], uint64(off))
			if _, err := w.Write(kb[:]); err != nil {
				return err
			}
		}
		var foot [indexFooterBytes]byte
		binary.LittleEndian.PutUint64(foot[0:8], uint64(totalSize))
		copy(foot[8:12], indexMagicEnd)
		_, err := w.Write(foot[:])
		return err
	})
	if err == nil {
		s.mainIno, s.mainMtimeNS = ino, fi.ModTime().UnixNano()
		s.indexDirty = false
	}
}

// SaveIndex writes .sigcli/index if the store has changed since the last index
// save and no edits are waiting to be folded.
func (s *Store) SaveIndex() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.indexDirty && len(s.overlay) == 0 {
		s.saveIndexLocked()
		s.indexDirty = false // disposable cache: do not spin on write failure
	}
}

// rawLineAt reads the line at off (excluding '\n'), using a single ReadAt when
// length > 0 and validating the JSON item framing before falling back to lineAt.
func (s *Store) rawLineAt(off int64, length uint32) ([]byte, error) {
	if length > 0 {
		buf := make([]byte, int(length)+1)
		n, err := s.f.ReadAt(buf, off)
		if (err == nil || errors.Is(err, io.EOF)) && n == int(length)+1 && buf[length] == '\n' {
			line := buf[:length]
			if bytes.HasPrefix(line, prefItem) && line[len(line)-1] == '}' {
				return line, nil
			}
		}
	}
	return s.lineAt(off)
}

func (s *Store) itemAtLen(off int64, length uint32) (*backuppb.ChatItem, int64, error) {
	if c, ok := s.overlay[off]; ok {
		return c.frame.GetChatItem(), c.oldLen, nil
	}
	line, err := s.rawLineAt(off, length)
	if err != nil {
		return nil, 0, err
	}
	f, err := sigjson.Parse(line)
	if err != nil {
		return nil, 0, err
	}
	if f.GetChatItem() == nil {
		return nil, 0, errors.New("line is not a chat item")
	}
	return f.GetChatItem(), int64(len(line)) + 1, nil
}

// ChatItemsPage returns up to limit chat items of chat sent at or before
// before (unix ms; 0 for no bound), oldest first, reading only the requested
// lines via ReadAt instead of scanning main.jsonl or decoding the whole chat.
func (s *Store) ChatItemsPage(chat uint64, before int64, limit int) ([]*backuppb.ChatItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[chat]
	if !ok || s.f == nil || s.rescan {
		return nil, nil
	}
	spans, err := s.ensureChatSpansLocked(chat, c)
	if err != nil {
		return nil, err
	}
	hi := len(spans)
	if before > 0 {
		for hi > 0 && int64(spans[hi-1].origSent) > before {
			hi--
		}
	}
	capHint := hi
	if limit > 0 && limit < capHint {
		capHint = limit
	}
	out := make([]*backuppb.ChatItem, 0, capHint)
	for i := hi - 1; i >= 0; i-- {
		sp := spans[i]
		it, _, err := s.itemAtLen(sp.off, sp.length)
		if err != nil {
			return nil, err
		}
		if it == nil {
			continue // removed in pending overlay
		}
		out = append(out, it)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	slices.Reverse(out)
	return out, nil
}

// EachChatItemNewest walks chat's saved items newest-first via ReadAt, skipping
// lines for which maybe returns false before decoding protojson, until yield
// returns false.
func (s *Store) EachChatItemNewest(chat uint64, maybe func(line []byte) bool, yield func(it *backuppb.ChatItem) bool) error {
	s.mu.Lock()
	c, ok := s.chats[chat]
	if !ok || s.f == nil || s.rescan {
		s.mu.Unlock()
		return nil
	}
	spans, err := s.ensureChatSpansLocked(chat, c)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	// Snapshot the span slice so we don't hold s.mu across yield callbacks.
	snap := append([]itemSpan(nil), spans...)
	s.mu.Unlock()

	for i := len(snap) - 1; i >= 0; i-- {
		sp := snap[i]
		s.mu.Lock()
		if ch, overlaid := s.overlay[sp.off]; overlaid {
			it := ch.frame.GetChatItem()
			s.mu.Unlock()
			if it == nil {
				continue
			}
			if !yield(it) {
				return nil
			}
			continue
		}
		if s.f == nil {
			s.mu.Unlock()
			return nil
		}
		line, err := s.rawLineAt(sp.off, sp.length)
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if maybe != nil && !maybe(line) {
			continue
		}
		fr, err := sigjson.Parse(line)
		if err != nil {
			return err
		}
		if it := fr.GetChatItem(); it != nil && !yield(it) {
			return nil
		}
	}
	return nil
}
