package tgexport

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// span is where one message lies in result.json: from its "{" to its "}".
type span struct {
	id  int64
	off int64
	n   int64
}

func (s span) end() int64 { return s.off + s.n }

// scanner walks a result.json of any size holding only the value it is on:
// a file of 100,000 messages is read through a buffer the size of its
// largest message.
type scanner struct {
	r    io.Reader
	buf  []byte
	pos  int   // next byte to look at
	end  int   // bytes of buf that are filled
	base int64 // file offset of buf[0]
	eof  bool
}

const (
	minScannerBuf = 64
	maxScannerBuf = 256 << 10
)

func newScanner(r io.Reader, base, hint int64) *scanner {
	n := maxScannerBuf
	if hint >= 0 && hint < maxScannerBuf {
		n = max(minScannerBuf, int(hint)+1)
	}
	return &scanner{r: r, buf: make([]byte, n), base: base}
}

func (s *scanner) offset() int64 { return s.base + int64(s.pos) }

func (s *scanner) errorf(format string, args ...any) error {
	return fmt.Errorf("result.json at byte %d: %s", s.offset(), fmt.Sprintf(format, args...))
}

// more reads further, keeping the buffer from index keep on (which moves to
// index 0). It reports whether anything was read.
func (s *scanner) more(keep int) (bool, error) {
	if s.eof {
		return false, nil
	}
	if keep > 0 {
		copy(s.buf, s.buf[keep:s.end])
		s.base += int64(keep)
		s.pos -= keep
		s.end -= keep
	}
	if s.end == len(s.buf) {
		s.buf = append(s.buf, make([]byte, len(s.buf))...)
	}
	for {
		n, err := s.r.Read(s.buf[s.end:])
		s.end += n
		if err == io.EOF {
			s.eof = true
			return n > 0, nil
		}
		if err != nil || n > 0 {
			return n > 0, err
		}
	}
}

// next skips white space and returns the byte it stops at, without taking
// it; 0 at the end of the file.
func (s *scanner) next() (byte, error) {
	for {
		for ; s.pos < s.end; s.pos++ {
			switch c := s.buf[s.pos]; c {
			case ' ', '\n', '\r', '\t':
			default:
				return c, nil
			}
		}
		if ok, err := s.more(s.pos); err != nil || !ok {
			return 0, err
		}
	}
}

// expect skips white space and takes the byte c.
func (s *scanner) expect(c byte) error {
	got, err := s.next()
	if err != nil {
		return err
	}
	if got != c {
		return s.errorf("expected %q", c)
	}
	s.pos++
	return nil
}

// value takes the JSON value at pos. The bytes returned are good until the
// scanner is used again. It checks only that brackets and quotes pair up:
// what is inside a message is parsed when the message is asked for.
func (s *scanner) value() ([]byte, error) {
	mark, i := s.pos, s.pos
	depth, inString, escaped := 0, false, false
scan:
	for {
		if i >= s.end {
			ok, err := s.more(mark)
			i -= mark
			mark = 0
			if err != nil || !ok {
				s.pos = i
				return nil, errors.Join(err, s.errorf("the file ends inside a value"))
			}
		}
		c := s.buf[i]
		switch {
		case escaped:
			escaped = false
		case inString:
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
				if depth == 0 {
					i++
					break scan
				}
			}
		case c == '"':
			inString = true
		case c == '{' || c == '[':
			depth++
		case c == '}' || c == ']':
			if depth == 0 { // the end of a number or word, in its container
				break scan
			}
			if depth--; depth == 0 {
				i++
				break scan
			}
		case depth == 0 && (c == ',' || c == ' ' || c == '\n' || c == '\r' || c == '\t'):
			break scan
		}
		i++
	}
	s.pos = i
	if i == mark {
		return nil, s.errorf("expected a value")
	}
	return s.buf[mark:i], nil
}

// header walks from the "{" that opens the file to just past the "[" of
// "messages" and returns that offset.
func (s *scanner) header() (int64, error) {
	if err := s.expect('{'); err != nil {
		return 0, err
	}
	for first := true; ; first = false {
		c, err := s.next()
		if err != nil {
			return 0, err
		}
		if !first && c == ',' {
			s.pos++
			if c, err = s.next(); err != nil {
				return 0, err
			}
		}
		if c != '"' {
			return 0, s.errorf("no \"messages\" in this file")
		}
		raw, err := s.value()
		if err != nil {
			return 0, err
		}
		isMessages := bytes.Equal(raw, []byte(`"messages"`))
		if err := s.expect(':'); err != nil {
			return 0, err
		}
		if isMessages {
			if err := s.expect('['); err != nil {
				return 0, err
			}
			return s.offset(), nil
		}
		if _, err := s.next(); err != nil {
			return 0, err
		}
		if _, err := s.value(); err != nil {
			return 0, err
		}
	}
}

// messages walks the rest of "messages" and whatever follows it to the end
// of the file, calling add for each message. after says the scanner stands
// right behind a message (not behind the "[").
func (s *scanner) messages(after bool, add func(span) error) error {
	for {
		c, err := s.next()
		if err != nil {
			return err
		}
		if c == ']' {
			break
		}
		if after {
			if c != ',' {
				return s.errorf("expected , or ] after a message")
			}
			s.pos++
			if c, err = s.next(); err != nil {
				return err
			}
		}
		if c != '{' {
			return s.errorf("expected a message")
		}
		off := s.offset()
		raw, err := s.value()
		if err != nil {
			return err
		}
		id, err := messageID(raw)
		if err != nil {
			return fmt.Errorf("result.json at byte %d: %w", off, err)
		}
		if err := add(span{id: id, off: off, n: int64(len(raw))}); err != nil {
			return err
		}
		after = true
	}
	s.pos++ // the "]"
	// Keys a newer Telegram Desktop may write after "messages".
	for {
		c, err := s.next()
		if err != nil {
			return err
		}
		if c == '}' {
			s.pos++
			break
		}
		if c != ',' {
			return s.errorf("expected , or } after \"messages\"")
		}
		s.pos++
		if c, err = s.next(); err != nil {
			return err
		}
		if c != '"' {
			return s.errorf("expected a key")
		}
		if _, err := s.value(); err != nil {
			return err
		}
		if err := s.expect(':'); err != nil {
			return err
		}
		if _, err := s.next(); err != nil {
			return err
		}
		if _, err := s.value(); err != nil {
			return err
		}
	}
	if c, err := s.next(); err != nil || c != 0 || !s.eof {
		return errors.Join(err, s.errorf("unexpected text after the closing }"))
	}
	return nil
}

// messageID reads a message's id: its first key in every export, any key
// otherwise.
func messageID(raw []byte) (int64, error) {
	if rest, ok := bytes.CutPrefix(bytes.TrimLeft(raw[1:], " \n\r\t"), []byte(`"id"`)); ok {
		rest = bytes.TrimLeft(rest, " \n\r\t")
		if len(rest) > 0 && rest[0] == ':' {
			rest = bytes.TrimLeft(rest[1:], " \n\r\t")
			end := 0
			for end < len(rest) && (rest[end] == '-' || (rest[end] >= '0' && rest[end] <= '9')) {
				end++
			}
			delim := end < len(rest) && (rest[end] == ',' || rest[end] == '}' || rest[end] == ' ' || rest[end] == '\n' || rest[end] == '\r' || rest[end] == '\t')
			if delim {
				if id, err := strconv.ParseInt(string(rest[:end]), 10, 64); err == nil {
					return id, nil
				}
			}
		}
	}
	v, err := ParseValue(raw, messageIndent)
	if err != nil {
		return 0, err
	}
	if id, ok := v.Get("id"); ok {
		if n, ok := id.Int(); ok {
			return n, nil
		}
	}
	return 0, errors.New("a message without a whole-number \"id\"")
}

// parseASCIIInt64 parses a base-10 signed integer directly from bytes without
// allocating a string.
func parseASCIIInt64(b []byte) (int64, bool) {
	if len(b) == 0 {
		return 0, false
	}
	neg := false
	if b[0] == '-' {
		neg = true
		b = b[1:]
		if len(b) == 0 {
			return 0, false
		}
	}
	var u uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		if u > (1<<63)/10 {
			return 0, false
		}
		u = u*10 + uint64(c-'0')
	}
	if neg {
		if u > 1<<63 {
			return 0, false
		}
		return -int64(u), true
	}
	if u >= 1<<63 {
		return 0, false
	}
	return int64(u), true
}

// RawDateUnix reads a raw message object's unix timestamp (seconds) from its
// top-level "date_unixtime" field without parsing the full JSON value. It
// returns ok=false if either "date" or a valid "date_unixtime" is not found at
// the top level, in which case the caller falls back to DecodeMessage.
func RawDateUnix(raw []byte) (int64, bool) {
	i := 0
	skipWS := func() {
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\n' || raw[i] == '\r' || raw[i] == '\t') {
			i++
		}
	}
	skipString := func() (int, int, bool) {
		if i >= len(raw) || raw[i] != '"' {
			return 0, 0, false
		}
		i++
		start := i
		for i < len(raw) {
			if raw[i] == '\\' {
				i += 2
				continue
			}
			if raw[i] == '"' {
				end := i
				i++
				return start, end, true
			}
			i++
		}
		return 0, 0, false
	}
	skipValue := func() bool {
		skipWS()
		if i >= len(raw) {
			return false
		}
		switch raw[i] {
		case '"':
			_, _, ok := skipString()
			return ok
		case '{', '[':
			depth := 0
			for i < len(raw) {
				switch raw[i] {
				case '"':
					if _, _, ok := skipString(); !ok {
						return false
					}
					continue
				case '{', '[':
					depth++
				case '}', ']':
					depth--
					if depth == 0 {
						i++
						return true
					}
				}
				i++
			}
			return false
		default:
			for i < len(raw) && raw[i] != ',' && raw[i] != '}' && raw[i] != ' ' && raw[i] != '\n' && raw[i] != '\r' && raw[i] != '\t' {
				i++
			}
			return true
		}
	}

	skipWS()
	if i >= len(raw) || raw[i] != '{' {
		return 0, false
	}
	i++
	hasDate, hasUnix := false, false
	var unix int64
	for first := true; ; first = false {
		skipWS()
		if i >= len(raw) || raw[i] == '}' {
			return 0, false
		}
		if !first {
			if raw[i] != ',' {
				return 0, false
			}
			i++
			skipWS()
		}
		ks, ke, ok := skipString()
		if !ok {
			return 0, false
		}
		key := raw[ks:ke]
		skipWS()
		if i >= len(raw) || raw[i] != ':' {
			return 0, false
		}
		i++
		skipWS()
		switch {
		case bytes.Equal(key, []byte("date")):
			if !skipValue() {
				return 0, false
			}
			hasDate = true
			if hasUnix {
				return unix, true
			}
		case bytes.Equal(key, []byte("date_unixtime")):
			vs, ve, ok := skipString()
			if !ok {
				return 0, false
			}
			n, ok := parseASCIIInt64(raw[vs:ve])
			if !ok {
				return 0, false
			}
			unix, hasUnix = n, true
			if hasDate {
				return unix, true
			}
		default:
			if !skipValue() {
				return 0, false
			}
		}
	}
}
