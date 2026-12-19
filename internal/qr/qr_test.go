package qr

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestShowPutsTheHeadingOverTheCodeAndClearsOnlyATerminal(t *testing.T) {
	var out bytes.Buffer
	Show(&out, "Scan this.", "https://example.org/link")
	got := out.String()
	if !strings.HasPrefix(got, "Scan this.\n") {
		t.Fatalf("heading first: %q", got[:min(len(got), 40)])
	}
	if !strings.ContainsAny(got, "█▀▄") {
		t.Fatal("no code drawn")
	}
	// A buffer is not a terminal: nothing is cleared, so a log keeps every line.
	if strings.Contains(got, "\x1b[") {
		t.Fatal("escape codes written to something that is not a terminal")
	}
}

// decodeMatrix verifies every ISO/IEC 18004 structural invariant of m (format
// BCH, version BCH, dark module, Reed-Solomon syndromes) and decodes its
// byte-mode payload back to text.
func decodeMatrix(t *testing.T, m *matrix) string {
	t.Helper()
	n := m.size
	ver := (n - 17) / 4
	if ver < 1 || ver >= len(versions) || 17+4*ver != n {
		t.Fatalf("invalid matrix size %d", n)
	}
	if !m.black(8, n-8) {
		t.Fatalf("v%d: fixed dark module missing", ver)
	}
	// Read both copies of the 15-bit format information and verify BCH(15,5).
	coords1 := [15][2]int{
		{0, 8}, {1, 8}, {2, 8}, {3, 8}, {4, 8}, {5, 8}, {7, 8}, {8, 8},
		{8, 7}, {8, 5}, {8, 4}, {8, 3}, {8, 2}, {8, 1}, {8, 0},
	}
	coords2 := [15][2]int{
		{8, n - 1}, {8, n - 2}, {8, n - 3}, {8, n - 4}, {8, n - 5}, {8, n - 6}, {8, n - 7},
		{n - 8, 8}, {n - 7, 8}, {n - 6, 8}, {n - 5, 8}, {n - 4, 8}, {n - 3, 8}, {n - 2, 8}, {n - 1, 8},
	}
	var f1, f2 uint16
	for i := range 15 {
		f1 <<= 1
		if m.black(coords1[i][0], coords1[i][1]) {
			f1 |= 1
		}
		f2 <<= 1
		if m.black(coords2[i][0], coords2[i][1]) {
			f2 |= 1
		}
	}
	if f1 != f2 {
		t.Fatalf("v%d: format copies differ: %015b vs %015b", ver, f1, f2)
	}
	unmaskedFmt := f1 ^ 0x5412
	rem := unmaskedFmt
	for i := 14; i >= 10; i-- {
		if rem&(1<<i) != 0 {
			rem ^= 0x537 << (i - 10)
		}
	}
	if rem != 0 {
		t.Fatalf("v%d: format BCH failed (rem=%b)", ver, rem)
	}
	ecLevel := (unmaskedFmt >> 13) & 3
	if ecLevel != 0 { // 0b00 = EC level M
		t.Fatalf("v%d: ecLevel=%d, want 0 (M)", ver, ecLevel)
	}
	mask := int((unmaskedFmt >> 10) & 7)

	// Verify both copies of the 18-bit version info for versions >= 7.
	if ver >= 7 {
		var v1, v2 uint32
		for i := range 18 {
			if m.black(i/3, n-11+i%3) {
				v1 |= 1 << i
			}
			if m.black(n-11+i%3, i/3) {
				v2 |= 1 << i
			}
		}
		if v1 != v2 || int(v1>>12) != ver {
			t.Fatalf("v%d: version info mismatch: %018b vs %018b", ver, v1, v2)
		}
		vrem := v1
		for i := 17; i >= 12; i-- {
			if vrem&(1<<i) != 0 {
				vrem ^= 0x1f25 << (i - 12)
			}
		}
		if vrem != 0 {
			t.Fatalf("v%d: version BCH failed (rem=%b)", ver, vrem)
		}
	}

	// Extract unmasked codewords in zigzag order.
	spec := versions[ver]
	nBlocks := spec.g1Blocks + spec.g2Blocks
	totalCW := spec.g1Blocks*(spec.g1Data+spec.ecPerBlock) + spec.g2Blocks*(spec.g2Data+spec.ecPerBlock)
	codewords := make([]byte, totalCW)
	bitIdx := 0
	up := true
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for step := range n {
			y := step
			if up {
				y = n - 1 - step
			}
			for dx := range 2 {
				x := right - dx
				if m.fn[y*n+x] {
					continue
				}
				if bitIdx < totalCW*8 {
					b := m.black(x, y)
					if maskBit(mask, x, y) {
						b = !b
					}
					if b {
						codewords[bitIdx>>3] |= 1 << (7 - (bitIdx & 7))
					}
					bitIdx++
				}
			}
		}
		up = !up
	}

	// De-interleave data and EC blocks, verifying RS syndromes for every block.
	dataBlocks := make([][]byte, nBlocks)
	ecBlocks := make([][]byte, nBlocks)
	for i := range spec.g1Blocks {
		dataBlocks[i] = make([]byte, spec.g1Data)
	}
	for i := range spec.g2Blocks {
		dataBlocks[spec.g1Blocks+i] = make([]byte, spec.g2Data)
	}
	for i := range nBlocks {
		ecBlocks[i] = make([]byte, spec.ecPerBlock)
	}
	pos := 0
	for col := range max(spec.g1Data, spec.g2Data) {
		for b := range nBlocks {
			if col < len(dataBlocks[b]) {
				dataBlocks[b][col] = codewords[pos]
				pos++
			}
		}
	}
	for col := range spec.ecPerBlock {
		for b := range nBlocks {
			ecBlocks[b][col] = codewords[pos]
			pos++
		}
	}
	var data []byte
	for b := range nBlocks {
		full := append(append([]byte(nil), dataBlocks[b]...), ecBlocks[b]...)
		for rootIdx := range spec.ecPerBlock {
			// Evaluate polynomial at alpha^rootIdx: every RS syndrome must be 0.
			alpha := gfExp[rootIdx]
			var acc byte
			for _, coeff := range full {
				acc = gfMul(acc, alpha) ^ coeff
			}
			if acc != 0 {
				t.Fatalf("v%d block %d syndrome %d = %d, want 0", ver, b, rootIdx, acc)
			}
		}
		data = append(data, dataBlocks[b]...)
	}

	// Parse byte-mode header and payload.
	mode := data[0] >> 4
	if mode != 0b0100 {
		t.Fatalf("v%d: mode=%b, want 0100 (byte)", ver, mode)
	}
	var length int
	var raw []byte
	if ver < 10 {
		length = int((data[0]&0x0f)<<4 | (data[1] >> 4))
		raw = make([]byte, length)
		for i := range length {
			raw[i] = (data[1+i]&0x0f)<<4 | (data[2+i] >> 4)
		}
	} else {
		length = int(data[0]&0x0f)<<12 | int(data[1])<<4 | int(data[2]>>4)
		raw = make([]byte, length)
		for i := range length {
			raw[i] = (data[2+i]&0x0f)<<4 | (data[3+i] >> 4)
		}
	}
	return string(raw)
}

func TestEncodeRoundTripAllVersionsAndLinkingPayloads(t *testing.T) {
	// Realistic WhatsApp, Telegram, and Signal linking payloads plus empty/short.
	cases := []string{
		"",
		"a",
		"tg://login?token=AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA",
		"sgnl://linkdevice?uuid=550e8400-e29b-41d4-a716-446655440000&pub_key=BW3pN2xK8sM1vQ9rT4uY6wZ0aB3cD5eF7gH9iJ1kL3mN&capabilities=backup",
		"2@" + strings.Repeat("AbCdEf0123456789+/", 12) + ",1",
	}
	for _, tc := range cases {
		m, err := encode(tc)
		if err != nil {
			t.Fatalf("encode(%d bytes): %v", len(tc), err)
		}
		if got := decodeMatrix(t, m); got != tc {
			t.Fatalf("round-trip mismatch for %d bytes: got %q, want %q", len(tc), got, tc)
		}
	}

	// Exact capacity boundaries for every version 1..20.
	for v := 1; v < len(versions); v++ {
		s := versions[v]
		totalData := s.g1Blocks*s.g1Data + s.g2Blocks*s.g2Data
		overhead := 2
		if v >= 10 {
			overhead = 3
		}
		capBytes := totalData - overhead
		payload := fmt.Sprintf("v%02d:", v) + strings.Repeat("0123456789abcdef", capBytes/16+1)
		payload = payload[:capBytes]
		m, err := encode(payload)
		if err != nil {
			t.Fatalf("v%d (%d bytes): %v", v, capBytes, err)
		}
		if m.size != 17+4*v {
			t.Fatalf("v%d: size=%d, want %d", v, m.size, 17+4*v)
		}
		if got := decodeMatrix(t, m); got != payload {
			t.Fatalf("v%d: decoded payload mismatch", v)
		}
	}

	// Over-capacity payload returns an error cleanly.
	if _, err := encode(strings.Repeat("x", 667)); err == nil {
		t.Fatal("expected error for oversized payload")
	}
}
