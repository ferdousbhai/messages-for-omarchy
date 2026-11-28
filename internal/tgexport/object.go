package tgexport

import (
	"fmt"
	"slices"
	"strconv"
	"time"
)

// kept is what a typed value remembers of the JSON object it was read from,
// so writing it back loses nothing: the order every key came in, and the
// keys this package has no field for.
type kept struct {
	order   []string
	unknown []Field
}

func (k *kept) had(key string) bool {
	return k != nil && slices.Contains(k.order, key)
}

// dec reads the keys of one JSON object into Go fields and notes which keys
// nothing asked for.
type dec struct {
	what   string
	fields []Field
	used   []bool
	err    error
}

func newDec(v Value, what string) *dec {
	d := &dec{what: what, fields: v.fields, used: make([]bool, len(v.fields))}
	if v.kind != KindObject {
		d.err = fmt.Errorf("%s is not an object", what)
	}
	for i, f := range v.fields {
		for _, g := range v.fields[:i] {
			if f.Key == g.Key {
				d.fail(f.Key, "there once")
			}
		}
	}
	return d
}

func (d *dec) fail(key, want string) {
	if d.err == nil {
		d.err = fmt.Errorf("%s: %q is not %s", d.what, key, want)
	}
}

func (d *dec) has(key string) bool {
	return slices.ContainsFunc(d.fields, func(f Field) bool { return f.Key == key })
}

func (d *dec) get(key string) (Value, bool) {
	for i, f := range d.fields {
		if f.Key == key {
			d.used[i] = true
			return f.Value, true
		}
	}
	return Value{}, false
}

func (d *dec) str(key string, dst *string) {
	if v, ok := d.get(key); ok {
		if v.kind != KindString {
			d.fail(key, "a string")
		}
		*dst = v.s
	}
}

func (d *dec) num(key string, dst *int64) {
	if v, ok := d.get(key); ok {
		n, ok := v.Int()
		if !ok {
			d.fail(key, "a whole number")
		}
		*dst = n
	}
}

func (d *dec) boolean(key string, dst *bool) {
	if v, ok := d.get(key); ok {
		if v.kind != KindBool {
			d.fail(key, "true or false")
		}
		*dst = v.b
	}
}

// name reads a display name: a string, or null for none.
func (d *dec) name(key string, dst *string) {
	if v, ok := d.get(key); ok {
		if v.kind != KindString && v.kind != KindNull {
			d.fail(key, "a string or null")
		}
		*dst = v.s
	}
}

// list reads an array's items.
func (d *dec) list(key string) []Value {
	v, ok := d.get(key)
	if ok && v.kind != KindArray {
		d.fail(key, "an array")
	}
	return v.items
}

// kept is the object's key order and its keys nothing read.
func (d *dec) kept() *kept {
	k := &kept{order: make([]string, len(d.fields))}
	for i, f := range d.fields {
		k.order[i] = f.Key
		if !d.used[i] {
			k.unknown = append(k.unknown, f)
		}
	}
	return k
}

// enc collects an object's keys in the order Telegram Desktop writes them.
type enc struct {
	k      *kept
	fields []Field
}

func (e *enc) put(key string, v Value) { e.fields = append(e.fields, Field{key, v}) }

// str writes a string unless it is empty, as most text keys are.
func (e *enc) str(key, s string) {
	if s != "" {
		e.put(key, String(s))
	}
}

// num writes a number unless it is zero.
func (e *enc) num(key string, n int64) {
	if n != 0 {
		e.put(key, Int(n))
	}
}

// object is the keys put so far as a JSON object. For a value that was read
// from one, keys keep the order they were read in, unknown ones included; a
// key that is new goes after the key Telegram Desktop writes before it.
func (e *enc) object() Value {
	if e.k == nil {
		return Object(e.fields...)
	}
	out := make([]Field, 0, len(e.fields)+len(e.k.unknown))
	for _, key := range e.k.order {
		if i := fieldIndex(e.fields, key); i >= 0 {
			out = append(out, e.fields[i])
		} else if i := fieldIndex(e.k.unknown, key); i >= 0 {
			out = append(out, e.k.unknown[i])
		}
	}
	at := 0 // where the next new key goes
	for _, f := range e.fields {
		if i := fieldIndex(out, f.Key); i >= 0 {
			at = i + 1
			continue
		}
		out = slices.Insert(out, at, f)
		at++
	}
	return Object(out...)
}

func fieldIndex(fields []Field, key string) int {
	return slices.IndexFunc(fields, func(f Field) bool { return f.Key == key })
}

const isoLayout = "2006-01-02T15:04:05"

// isoDate remembers a date as it was read. The export writes local time
// without a zone, so the text depends on the zone of the computer that wrote
// it; a date that has not changed is written back as it was read, not as
// this computer's zone would put it now.
type isoDate struct {
	text string
	unix int64
}

func (d *isoDate) format(t time.Time, loc *time.Location) string {
	if d.text != "" && d.unix == t.Unix() {
		return d.text
	}
	return t.In(loc).Format(isoLayout)
}

// parse reads a date written with its unix time beside it (unixText, the
// instant itself) or without ("" for unixText: the text is local time).
func (d *isoDate) parse(text, unixText string, loc *time.Location) (time.Time, error) {
	var t time.Time
	if unixText != "" {
		n, err := strconv.ParseInt(unixText, 10, 64)
		if err != nil {
			return t, fmt.Errorf("bad unix time %q", unixText)
		}
		t = time.Unix(n, 0).In(loc)
	} else {
		var err error
		if t, err = time.ParseInLocation(isoLayout, text, loc); err != nil {
			return t, fmt.Errorf("bad date %q", text)
		}
	}
	d.text, d.unix = text, t.Unix()
	return t, nil
}
