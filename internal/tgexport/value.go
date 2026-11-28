package tgexport

import (
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"
)

// Kind is the JSON type of a Value.
type Kind uint8

const (
	KindNull Kind = iota
	KindBool
	KindNumber
	KindString
	KindArray
	KindObject
)

// Value is a JSON value as Telegram Desktop's export lays it out: object
// keys keep their order, numbers keep their digits, and each array or
// object remembers how it was indented. It is how this package holds
// anything it has no Go field for, so nothing is lost or reordered when a
// message is read, changed and written back. The zero Value is null.
type Value struct {
	kind   Kind
	b      bool
	s      string // a string's text, or a number as written
	items  []Value
	fields []Field
	// shift: an array or object puts its items one column right of the line
	// it opens on, plus shift. The export has a few places where that is not
	// zero ("reactions", formatted text inside a poll).
	shift int8
	// inline: written on one line without spaces ("[]", "[1,2]").
	inline bool
}

// Field is one key of an object, in its place.
type Field struct {
	Key   string
	Value Value
}

func Null() Value            { return Value{} }
func Bool(b bool) Value      { return Value{kind: KindBool, b: b} }
func Int(n int64) Value      { return Value{kind: KindNumber, s: strconv.FormatInt(n, 10)} }
func String(s string) Value  { return Value{kind: KindString, s: s} }
func Array(v ...Value) Value { return Value{kind: KindArray, items: v} }
func Object(f ...Field) Value {
	return Value{kind: KindObject, fields: f}
}

// Float is a number written with six decimals ("51.507400"), as the export
// writes coordinates.
func Float(f float64) Value {
	return Value{kind: KindNumber, s: strconv.FormatFloat(f, 'f', 6, 64)}
}

// Number is a number written exactly as lit.
func Number(lit string) Value { return Value{kind: KindNumber, s: lit} }

// InlineArray is an array written on one line: "[]", or "[0,2]" as the
// "completed" list of a to-do action is.
func InlineArray(v ...Value) Value { return Value{kind: KindArray, items: v, inline: true} }

// NameOrNull is a display name, null when there is none (a deleted account):
// how the export writes "from", "actor", "inviter" and each of "members".
func NameOrNull(name string) Value {
	if name == "" {
		return Null()
	}
	return String(name)
}

// Names is a list of display names ("members"), null for each empty one.
func Names(names ...string) Value {
	items := make([]Value, len(names))
	for i, n := range names {
		items[i] = NameOrNull(n)
	}
	return Array(items...)
}

// Stringified is v written as the export would write it as a message field,
// then put in a string. Telegram Desktop does this to "invoice_information"
// and to the "peers" of a "requested_peer" action.
func Stringified(v Value) Value {
	return String(string(v.AppendJSON(nil, fieldIndent)))
}

func (v Value) Kind() Kind      { return v.kind }
func (v Value) IsNull() bool    { return v.kind == KindNull }
func (v Value) Items() []Value  { return v.items }
func (v Value) Fields() []Field { return v.fields }

// Str is a string's text.
func (v Value) Str() (string, bool) { return v.s, v.kind == KindString }

// Bool is a boolean's value.
func (v Value) Bool() (bool, bool) { return v.b, v.kind == KindBool }

// Int is a whole number's value.
func (v Value) Int() (int64, bool) {
	if v.kind != KindNumber {
		return 0, false
	}
	n, err := strconv.ParseInt(v.s, 10, 64)
	return n, err == nil
}

// Float is a number's value.
func (v Value) Float() (float64, bool) {
	if v.kind != KindNumber {
		return 0, false
	}
	f, err := strconv.ParseFloat(v.s, 64)
	return f, err == nil
}

// Get is the value of an object's key.
func (v Value) Get(key string) (Value, bool) {
	for _, f := range v.fields {
		if f.Key == key {
			return f.Value, true
		}
	}
	return Value{}, false
}

func (v Value) shifted(n int8) Value {
	v.shift = n
	return v
}

// AppendJSON writes v the way Telegram Desktop does: one space of
// indentation per level, ": " after a key, nothing after the last item.
// indent is the indentation of the line v starts on (the line of its key, or
// of v itself as an array item).
func (v Value) AppendJSON(dst []byte, indent int) []byte {
	switch v.kind {
	case KindBool:
		if v.b {
			return append(dst, "true"...)
		}
		return append(dst, "false"...)
	case KindNumber:
		return append(dst, v.s...)
	case KindString:
		return appendString(dst, v.s)
	case KindArray:
		if v.inline {
			dst = append(dst, '[')
			for i, it := range v.items {
				if i > 0 {
					dst = append(dst, ',')
				}
				dst = it.AppendJSON(dst, indent)
			}
			return append(dst, ']')
		}
		item := indent + 1 + int(v.shift)
		dst = append(dst, '[')
		for i, it := range v.items {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendLine(dst, item)
			dst = it.AppendJSON(dst, item)
		}
		dst = appendLine(dst, item-1)
		return append(dst, ']')
	case KindObject:
		if v.inline {
			dst = append(dst, '{')
			for i, f := range v.fields {
				if i > 0 {
					dst = append(dst, ',')
				}
				dst = appendString(dst, f.Key)
				dst = append(dst, ':')
				dst = f.Value.AppendJSON(dst, indent)
			}
			return append(dst, '}')
		}
		item := indent + 1 + int(v.shift)
		dst = append(dst, '{')
		for i, f := range v.fields {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendLine(dst, item)
			dst = appendString(dst, f.Key)
			dst = append(dst, ": "...)
			dst = f.Value.AppendJSON(dst, item)
		}
		dst = appendLine(dst, item-1)
		return append(dst, '}')
	}
	return append(dst, "null"...)
}

func appendLine(dst []byte, indent int) []byte {
	dst = append(dst, '\n')
	for ; indent > 0; indent-- {
		dst = append(dst, ' ')
	}
	return dst
}

// appendString writes s quoted with the export's escapes: \n, \r, \t, \",
// \\, other control characters as \u00XX in upper-case hex, and the line and
// paragraph separators as \u2028 and \u2029. Everything else, "/" and
// non-ASCII text included, is written as it is, but bytes that are not
// UTF-8 become U+FFFD, as Qt makes them when Telegram Desktop reads text:
// result.json is then valid JSON whatever a sender put in a name or a file
// name.
func appendString(dst []byte, s string) []byte {
	const hex = "0123456789ABCDEF"
	dst = append(dst, '"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= utf8.RuneSelf:
			r, size := utf8.DecodeRuneInString(s[i:])
			switch {
			case r == utf8.RuneError && size == 1:
				dst = utf8.AppendRune(dst, utf8.RuneError)
			case r == 0x2028 || r == 0x2029:
				dst = append(dst, `\u202`...)
				dst = append(dst, '8'+byte(r-0x2028))
			default:
				dst = append(dst, s[i:i+size]...)
			}
			i += size - 1
		case c == '\n':
			dst = append(dst, `\n`...)
		case c == '\r':
			dst = append(dst, `\r`...)
		case c == '\t':
			dst = append(dst, `\t`...)
		case c == '"':
			dst = append(dst, `\"`...)
		case c == '\\':
			dst = append(dst, `\\`...)
		case c < 0x20:
			dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xf])
		default:
			dst = append(dst, c)
		}
	}
	return append(dst, '"')
}

// ParseValue reads one JSON value. indent is the indentation of the line it
// starts on, as for AppendJSON: with the same indent, a value written by
// Telegram Desktop is written back byte for byte.
func ParseValue(data []byte, indent int) (Value, error) {
	p := parser{data: data}
	p.space()
	v, err := p.valueAt(indent, 0)
	if err != nil {
		return Value{}, err
	}
	if p.space(); p.pos != len(p.data) {
		return Value{}, p.errorf("unexpected text after the value")
	}
	return v, nil
}

type parser struct {
	data []byte
	pos  int
}

func (p *parser) errorf(format string, args ...any) error {
	return fmt.Errorf("JSON at byte %d: %s", p.pos, fmt.Sprintf(format, args...))
}

// space skips white space. It returns the indentation of the line it ends
// on, or -1 if it stayed on the line it started on.
func (p *parser) space() int {
	col := -1
	for ; p.pos < len(p.data); p.pos++ {
		switch p.data[p.pos] {
		case '\n':
			col = 0
		case ' ', '\t', '\r':
			if col >= 0 {
				col++
			}
		default:
			return col
		}
	}
	return col
}

func (p *parser) peek() byte {
	if p.pos < len(p.data) {
		return p.data[p.pos]
	}
	return 0
}

const maxDepth = 512 // far deeper than any export; keeps hostile input off the stack

func (p *parser) valueAt(indent, depth int) (Value, error) {
	if depth > maxDepth {
		return Value{}, p.errorf("nested too deeply")
	}
	switch c := p.peek(); {
	case c == '"':
		s, err := p.str()
		return Value{kind: KindString, s: s}, err
	case c == '{' || c == '[':
		return p.container(indent, depth)
	case c == 't' && p.word("true"):
		return Bool(true), nil
	case c == 'f' && p.word("false"):
		return Bool(false), nil
	case c == 'n' && p.word("null"):
		return Null(), nil
	case c == '-' || (c >= '0' && c <= '9'):
		start := p.pos
		for p.pos < len(p.data) {
			c := p.data[p.pos]
			if (c < '0' || c > '9') && c != '-' && c != '+' && c != '.' && c != 'e' && c != 'E' {
				break
			}
			p.pos++
		}
		lit := string(p.data[start:p.pos])
		if _, err := strconv.ParseFloat(lit, 64); err != nil && !errors.Is(err, strconv.ErrRange) {
			return Value{}, p.errorf("bad number %q", lit)
		}
		return Number(lit), nil
	}
	return Value{}, p.errorf("unexpected %q", p.peek())
}

func (p *parser) word(w string) bool {
	if len(p.data)-p.pos >= len(w) && string(p.data[p.pos:p.pos+len(w)]) == w {
		p.pos += len(w)
		return true
	}
	return false
}

func (p *parser) container(indent, depth int) (Value, error) {
	open := p.data[p.pos]
	shut := byte(']')
	v := Value{kind: KindArray}
	if open == '{' {
		shut, v.kind = '}', KindObject
	}
	p.pos++
	col := p.space()
	v.inline = col < 0
	item := indent // items of a one-line value sit on its own line
	switch {
	case v.inline:
	case p.peek() == shut:
		v.shift = clampShift(col - indent)
	default:
		item = col
		v.shift = clampShift(col - indent - 1)
	}
	for first := true; ; first = false {
		if p.peek() == shut {
			p.pos++
			return v, nil
		}
		if !first {
			if p.peek() != ',' {
				return Value{}, p.errorf("expected , or %c", shut)
			}
			p.pos++
			p.space()
		}
		var key string
		if open == '{' {
			if p.peek() != '"' {
				return Value{}, p.errorf("expected a key")
			}
			var err error
			if key, err = p.str(); err != nil {
				return Value{}, err
			}
			if p.space(); p.peek() != ':' {
				return Value{}, p.errorf("expected : after a key")
			}
			p.pos++
			p.space()
		}
		val, err := p.valueAt(item, depth+1)
		if err != nil {
			return Value{}, err
		}
		if open == '{' {
			v.fields = append(v.fields, Field{key, val})
		} else {
			v.items = append(v.items, val)
		}
		p.space()
		if p.pos >= len(p.data) {
			return Value{}, p.errorf("unexpected end")
		}
	}
}

func clampShift(n int) int8 {
	return int8(max(-100, min(100, n)))
}

// str reads a quoted string, starting at its opening quote.
func (p *parser) str() (string, error) {
	p.pos++
	start := p.pos
	for i := start; i < len(p.data); i++ {
		switch p.data[i] {
		case '"': // nothing escaped: the common case
			p.pos = i + 1
			return string(p.data[start:i]), nil
		case '\\':
			return p.escaped(start, i)
		}
	}
	return "", p.errorf("unterminated string")
}

// escaped finishes str for a string with a backslash at i.
func (p *parser) escaped(start, i int) (string, error) {
	out := append([]byte(nil), p.data[start:i]...)
	for i < len(p.data) {
		c := p.data[i]
		switch {
		case c == '"':
			p.pos = i + 1
			return string(out), nil
		case c != '\\':
			out = append(out, c)
			i++
			continue
		}
		if i+1 >= len(p.data) {
			break
		}
		i += 2
		switch e := p.data[i-1]; e {
		case '"', '\\', '/':
			out = append(out, e)
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'u':
			r, ok := p.hex4(i)
			if !ok {
				p.pos = i
				return "", p.errorf("bad \\u escape")
			}
			i += 4
			if r >= 0xd800 && r < 0xdc00 && i+6 <= len(p.data) && p.data[i] == '\\' && p.data[i+1] == 'u' {
				if lo, ok := p.hex4(i + 2); ok && lo >= 0xdc00 && lo < 0xe000 {
					r = 0x10000 + (r-0xd800)<<10 + (lo - 0xdc00)
					i += 6
				}
			}
			out = utf8.AppendRune(out, r)
		default:
			p.pos = i
			return "", p.errorf("bad escape \\%c", e)
		}
	}
	p.pos = len(p.data)
	return "", p.errorf("unterminated string")
}

func (p *parser) hex4(i int) (rune, bool) {
	if i+4 > len(p.data) {
		return 0, false
	}
	n, err := strconv.ParseUint(string(p.data[i:i+4]), 16, 16)
	return rune(n), err == nil
}
