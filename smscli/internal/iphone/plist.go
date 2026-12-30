package iphone

import (
	"encoding/binary"
	"errors"
	"math"
	"unicode/utf16"
)

// uid is a reference within a keyed archive.
type uid uint64

var errPlist = errors.New("not a readable binary property list")

// parsePlist reads a binary property list, which is what a backup's own
// records are kept in: into map[string]any, []any, string, []byte, int64,
// float64, bool and uid.
func parsePlist(b []byte) (v any, err error) {
	if len(b) < 40 || string(b[:8]) != "bplist00" {
		return nil, errPlist
	}
	t := b[len(b)-32:]
	p := plist{b: b[:len(b)-32], offSize: int(t[6]), refSize: int(t[7])}
	n, top, table := binary.BigEndian.Uint64(t[8:]), binary.BigEndian.Uint64(t[16:]), binary.BigEndian.Uint64(t[24:])
	if p.offSize < 1 || p.offSize > 8 || p.refSize < 1 || p.refSize > 8 || table > uint64(len(p.b)) || n > (uint64(len(p.b))-table)/uint64(p.offSize) {
		return nil, errPlist
	}
	p.table, p.n = int(table), n
	return p.object(top, 0)
}

type plist struct {
	b                []byte
	offSize, refSize int
	table            int
	n                uint64
	read             int
}

func (p *plist) uint(at, size int) (uint64, error) {
	if at < 0 || size < 1 || size > 8 || at > len(p.b)-size {
		return 0, errPlist
	}
	var v uint64
	for _, c := range p.b[at : at+size] {
		v = v<<8 | uint64(c)
	}
	return v, nil
}

func (p *plist) object(ref uint64, depth int) (any, error) {
	// A list that refers to itself, or many times to the same, ends here.
	if p.read++; ref >= p.n || depth > 32 || p.read > 1<<18 {
		return nil, errPlist
	}
	off, err := p.uint(p.table+int(ref)*p.offSize, p.offSize)
	if err != nil || off >= uint64(p.table) {
		return nil, errPlist
	}
	at := int(off)
	kind, low := p.b[at]>>4, int(p.b[at]&15)
	at++
	switch kind {
	case 0:
		switch low {
		case 8, 9:
			return low == 9, nil
		}
		return nil, nil
	case 1:
		if low == 4 { // 16 bytes: only the low half is ever used
			v, err := p.uint(at+8, 8)
			return int64(v), err
		}
		v, err := p.uint(at, 1<<low)
		return int64(v), err
	case 2, 3:
		v, err := p.uint(at, 1<<low)
		if low == 2 {
			return float64(math.Float32frombits(uint32(v))), err
		}
		return math.Float64frombits(v), err
	case 8:
		v, err := p.uint(at, low+1)
		return uid(v), err
	}
	n := low
	if low == 15 {
		if at >= len(p.b) || p.b[at]>>4 != 1 || p.b[at]&15 > 3 {
			return nil, errPlist
		}
		size := 1 << (p.b[at] & 15)
		v, err := p.uint(at+1, size)
		if err != nil || v > uint64(len(p.b)) {
			return nil, errPlist
		}
		n, at = int(v), at+1+size
	}
	take := func(size int) ([]byte, error) {
		if size > len(p.b)-at {
			return nil, errPlist
		}
		return p.b[at : at+size], nil
	}
	refs := func(from, n int) ([]any, error) {
		list := make([]any, 0, min(n, 1024))
		for i := range n {
			r, err := p.uint(from+i*p.refSize, p.refSize)
			if err != nil {
				return nil, err
			}
			v, err := p.object(r, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		return list, nil
	}
	switch kind {
	case 4:
		return take(n)
	case 5:
		s, err := take(n)
		return string(s), err
	case 6:
		s, err := take(2 * n)
		if err != nil {
			return nil, err
		}
		u := make([]uint16, n)
		for i := range u {
			u[i] = binary.BigEndian.Uint16(s[2*i:])
		}
		return string(utf16.Decode(u)), nil
	case 10, 12:
		return refs(at, n)
	case 13:
		keys, err := refs(at, n)
		if err != nil {
			return nil, err
		}
		vals, err := refs(at+n*p.refSize, n)
		if err != nil {
			return nil, err
		}
		m := make(map[string]any, n)
		for i, k := range keys {
			if s, ok := k.(string); ok {
				m[s] = vals[i]
			}
		}
		return m, nil
	}
	return nil, errPlist
}
