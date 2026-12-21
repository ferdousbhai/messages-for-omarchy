package archive

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// entrySpan is the byte range of one rendered entry in _chat.txt (excluding
// its trailing EntrySep).
type entrySpan struct {
	off    int64
	length int64
}

// FileStamp identifies a file on disk for disposable cache validation.
type FileStamp struct {
	Ino     uint64 `json:"ino"`
	Size    int64  `json:"size"`
	MtimeNS int64  `json:"mtime_ns"`
	Missing bool   `json:"missing,omitempty"`
}

// ChatStat describes the on-disk state of one chat's _chat.txt and index.
type ChatStat struct {
	Dir    string
	Chat   FileStamp
	Index  FileStamp
	Usable bool // false when crash-recovery state requires a full load
}

func stampFromInfo(fi os.FileInfo) FileStamp {
	var ino uint64
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino = uint64(st.Ino)
	}
	return FileStamp{
		Ino:     ino,
		Size:    fi.Size(),
		MtimeNS: fi.ModTime().UnixNano(),
	}
}

func fileStamp(path string) (FileStamp, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return FileStamp{Missing: true}, nil
	}
	if err != nil {
		return FileStamp{}, err
	}
	return stampFromInfo(fi), nil
}

// StatChat returns the file stamps of jid's _chat.txt and index without
// loading the chat into memory.
func (a *Archive) StatChat(jid string) (ChatStat, bool, error) {
	a.mu.Lock()
	info, ok := a.meta[jid]
	if !ok {
		a.mu.Unlock()
		return ChatStat{}, false, nil
	}
	cp := *info
	a.mu.Unlock()

	dir := a.path(cp.Folder)
	chatSt, err := fileStamp(filepath.Join(dir, ChatFile))
	if err != nil {
		return ChatStat{}, true, err
	}
	idxSt, err := fileStamp(a.metaPath(indexDir, indexFileName(jid)))
	if err != nil {
		return ChatStat{}, true, err
	}
	usable := cp.Removing == nil && cp.Cutting == 0 && !cp.Deleting && cp.PrevFolder == ""
	return ChatStat{Dir: dir, Chat: chatSt, Index: idxSt, Usable: usable}, true, nil
}

// ChatIfLoaded returns the chat for jid if it is already loaded in memory,
// without triggering a disk read. clean reports whether memory matches disk
// (nothing dirty or pending).
func (a *Archive) ChatIfLoaded(jid string) (c *Chat, clean bool, ok bool) {
	a.mu.Lock()
	c, ok = a.chats[jid]
	a.mu.Unlock()
	if !ok {
		return nil, false, false
	}
	c.mu.Lock()
	loaded := c.loaded && !c.gone
	clean = loaded && !c.dirty && len(c.pending) == 0
	c.mu.Unlock()
	if !loaded {
		return nil, false, false
	}
	return c, clean, true
}

func formatSpanRow(r Row, off, length int64) string {
	from := "0"
	if r.FromMe {
		from = "1"
	}
	return strings.Join([]string{
		escapeField.Replace(r.ID),
		strconv.FormatInt(r.TS, 10),
		from,
		escapeField.Replace(r.Sender),
		strconv.FormatInt(off, 10),
		strconv.FormatInt(length, 10),
	}, "\t") + "\n"
}

// readIndexSpans parses .wacli/index/<jid>.tsv, accepting both legacy 4-column
// rows and 6-column rows with byte offsets/lengths.
func readIndexSpans(path string) (rows []Row, spans []entrySpan, hasSpans bool, torn bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, false, false, nil
	}
	if err != nil {
		return nil, nil, false, false, err
	}
	if len(data) == 0 {
		return nil, nil, false, false, nil
	}
	torn = data[len(data)-1] != '\n'
	capHint := bytes.Count(data, []byte("\n")) + 1
	rows = make([]Row, 0, capHint)
	spans = make([]entrySpan, 0, capHint)
	hasSpans = true
	s := string(data)
	for len(s) > 0 {
		var line string
		line, s, _ = strings.Cut(s, "\n")
		line = strings.TrimSuffix(line, "\r")
		id, rest, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		tsStr, rest, ok := strings.Cut(rest, "\t")
		if !ok {
			continue
		}
		fromMe, rest, ok := strings.Cut(rest, "\t")
		if !ok {
			continue
		}
		sender := rest
		sp := entrySpan{off: -1, length: -1}
		if tab := strings.IndexByte(rest, '\t'); tab >= 0 {
			sender = rest[:tab]
			offStr, lenStr, ok := strings.Cut(rest[tab+1:], "\t")
			if !ok || strings.IndexByte(lenStr, '\t') >= 0 {
				continue
			}
			off, err1 := strconv.ParseInt(offStr, 10, 64)
			length, err2 := strconv.ParseInt(lenStr, 10, 64)
			if err1 != nil || err2 != nil || off < 0 || length < 0 {
				continue
			}
			sp = entrySpan{off: off, length: length}
		} else {
			hasSpans = false
		}
		ts, err := strconv.ParseInt(tsStr, 10, 64)
		if err != nil {
			continue
		}
		if strings.IndexByte(id, '\\') >= 0 {
			id = unescapeField.Replace(id)
		}
		if strings.IndexByte(sender, '\\') >= 0 {
			sender = unescapeField.Replace(sender)
		}
		rows = append(rows, Row{ID: id, TS: ts, FromMe: fromMe == "1", Sender: sender})
		spans = append(spans, sp)
	}
	if len(rows) == 0 {
		hasSpans = false
	}
	return rows, spans, hasSpans, torn, nil
}

func (a *Archive) parseRow(jid string, row Row, text string) (Entry, error) {
	sender := ""
	if name := a.senderName; name != nil && (strings.Count(text, ": ") > 1 || strings.HasSuffix(text, ":")) {
		sender = name(jid, row)
	}
	return ParseAs(text, sender, a.opts.DateFormat, a.opts.Location)
}

// TailPage reads up to limit matching entries from the end of jid's _chat.txt
// using stored byte offsets via ReadAt, oldest first, without loading the full
// chat into memory. It also returns the total message count and the newest
// row's timestamp (unix seconds). When the index lacks valid spans or anything
// disagrees with _chat.txt on disk, used is false so the caller can fall back
// to a full Chat load.
func (a *Archive) TailPage(jid string, beforeMS int64, limit int, keep func(Row, Entry) bool) (lines []Line, total int, lastTS int64, used bool, err error) {
	a.mu.Lock()
	info, ok := a.meta[jid]
	if !ok {
		a.mu.Unlock()
		return nil, 0, 0, false, fmt.Errorf("unknown chat %s", jid)
	}
	cp := *info
	a.mu.Unlock()

	if cp.Removing != nil || cp.Cutting != 0 || cp.Deleting || cp.PrevFolder != "" {
		return nil, 0, 0, false, nil
	}
	chatPath := filepath.Join(a.path(cp.Folder), ChatFile)
	idxPath := a.metaPath(indexDir, indexFileName(jid))

	f, ferr := os.Open(chatPath)
	if errors.Is(ferr, os.ErrNotExist) {
		ist, ierr := os.Stat(idxPath)
		if errors.Is(ierr, os.ErrNotExist) || (ierr == nil && ist.Size() == 0) {
			return nil, 0, 0, true, nil
		}
		return nil, 0, 0, false, nil
	}
	if ferr != nil {
		return nil, 0, 0, false, ferr
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, 0, 0, false, err
	}
	chatSize := st.Size()

	rows, spans, hasSpans, idxTorn, err := readIndexSpans(idxPath)
	if err != nil || idxTorn {
		return nil, 0, 0, false, nil
	}
	if len(rows) == 0 {
		if chatSize == 0 {
			return nil, 0, 0, true, nil
		}
		return nil, 0, 0, false, nil
	}
	if !hasSpans || len(spans) != len(rows) {
		return nil, 0, 0, false, nil
	}
	sepLen := int64(len(EntrySep))
	var expect int64
	for _, sp := range spans {
		if sp.off != expect || sp.length < 0 {
			return nil, 0, 0, false, nil
		}
		expect = sp.off + sp.length + sepLen
	}
	if expect != chatSize {
		return nil, 0, 0, false, nil
	}

	total = len(rows)
	lastTS = rows[total-1].TS

	hi := total
	if beforeMS > 0 {
		for hi > 0 && rows[hi-1].TS*1000 > beforeMS {
			hi--
		}
	}
	capHint := hi
	if limit > 0 && limit < capHint {
		capHint = limit
	}
	out := make([]Line, 0, capHint)

	const chunkBytes = 256 << 10
	sepBytes := []byte(EntrySep)
	var buf []byte
	for hi > 0 {
		end := spans[hi-1].off + spans[hi-1].length + sepLen
		lo := hi - 1
		// Keep each ReadAt bounded to ~chunkBytes (and not wildly larger than
		// the remaining limit when limit is small).
		maxSpan := hi
		if limit > 0 {
			want := limit - len(out)
			if want <= 0 {
				break
			}
			// Read a modest window of rows so a 50-entry tail doesn't pull
			// hundreds of unnecessary entries when each line is short.
			if maxStep := want + 16; maxStep < hi {
				maxSpan = maxStep
			}
		}
		for lo > 0 && hi-lo < maxSpan && end-spans[lo-1].off <= chunkBytes {
			lo--
		}
		readStart := spans[lo].off
		if lo > 0 {
			readStart -= sepLen // include preceding EntrySep to verify alignment
		}
		need := int(end - readStart)
		buf = slices.Grow(buf[:0], need)[:need]
		if _, err := f.ReadAt(buf, readStart); err != nil {
			return nil, 0, 0, false, nil
		}
		for i := hi - 1; i >= lo; i-- {
			sp := spans[i]
			relStart := sp.off - readStart
			relEnd := relStart + sp.length
			if !bytes.Equal(buf[relEnd:relEnd+sepLen], sepBytes) {
				return nil, 0, 0, false, nil
			}
			if i > 0 && !bytes.Equal(buf[relStart-sepLen:relStart], sepBytes) {
				return nil, 0, 0, false, nil
			}
			raw := buf[relStart:relEnd]
			if bytes.Contains(raw, sepBytes) {
				return nil, 0, 0, false, nil
			}
			e, perr := a.parseRow(jid, rows[i], string(raw))
			if perr != nil {
				// If the raw slice doesn't even look like a header, the file
				// was edited out of alignment: fall back to full load.
				if !headerRE.Match(raw) {
					return nil, 0, 0, false, nil
				}
				continue
			}
			if keep != nil && !keep(rows[i], e) {
				continue
			}
			out = append(out, Line{Row: rows[i], Entry: e})
			if limit > 0 && len(out) >= limit {
				slices.Reverse(out)
				return out, total, lastTS, true, nil
			}
		}
		hi = lo
	}
	slices.Reverse(out)
	return out, total, lastTS, true, nil
}
