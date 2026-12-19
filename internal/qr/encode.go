package qr

import "errors"

// matrix is a square QR code symbol (ISO/IEC 18004, byte mode, EC level M).
type matrix struct {
	size int
	dark []bool
	fn   []bool // function modules (finder, separator, timing, alignment, format, version)
}

func newMatrix(size int) *matrix {
	return &matrix{size: size, dark: make([]bool, size*size), fn: make([]bool, size*size)}
}

func (m *matrix) black(x, y int) bool { return m.dark[y*m.size+x] }

func (m *matrix) setFn(x, y int, black bool) {
	i := y*m.size + x
	m.dark[i] = black
	m.fn[i] = true
}

// versionSpec holds the ISO/IEC 18004 Table 9 parameters for EC level M.
type versionSpec struct {
	ecPerBlock int
	g1Blocks   int
	g1Data     int
	g2Blocks   int
	g2Data     int
	align      []int
}

// versions is indexed by QR version (1..20, EC level M), supporting up to 666
// bytes — well above WhatsApp, Telegram, and Signal device-linking payloads.
var versions = [21]versionSpec{
	1:  {10, 1, 16, 0, 0, nil},
	2:  {16, 1, 28, 0, 0, []int{6, 18}},
	3:  {26, 1, 44, 0, 0, []int{6, 22}},
	4:  {18, 2, 32, 0, 0, []int{6, 26}},
	5:  {24, 2, 43, 0, 0, []int{6, 30}},
	6:  {16, 4, 27, 0, 0, []int{6, 34}},
	7:  {18, 4, 31, 0, 0, []int{6, 22, 38}},
	8:  {22, 2, 38, 2, 39, []int{6, 24, 42}},
	9:  {22, 3, 36, 2, 37, []int{6, 26, 46}},
	10: {26, 4, 43, 1, 44, []int{6, 28, 50}},
	11: {30, 1, 50, 4, 51, []int{6, 30, 54}},
	12: {22, 6, 36, 2, 37, []int{6, 32, 58}},
	13: {22, 8, 37, 1, 38, []int{6, 34, 62}},
	14: {24, 4, 40, 5, 41, []int{6, 26, 46, 66}},
	15: {24, 5, 41, 5, 42, []int{6, 26, 48, 70}},
	16: {28, 7, 45, 3, 46, []int{6, 26, 50, 74}},
	17: {28, 10, 46, 1, 47, []int{6, 30, 54, 78}},
	18: {26, 9, 43, 4, 44, []int{6, 30, 56, 82}},
	19: {26, 3, 44, 11, 45, []int{6, 30, 58, 86}},
	20: {26, 3, 41, 13, 42, []int{6, 34, 62, 90}},
}

// GF(256) with primitive polynomial x^8 + x^4 + x^3 + x^2 + 1 (0x11d).
var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := range 255 {
		gfExp[i] = byte(x)
		gfExp[i+255] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// rsGenerator returns the degree-n Reed-Solomon generator polynomial coefficients
// in descending power order, omitting the leading 1.
func rsGenerator(n int) []byte {
	g := []byte{1}
	for i := range n {
		root := gfExp[i]
		next := make([]byte, len(g)+1)
		for j, c := range g {
			next[j] ^= c
			next[j+1] ^= gfMul(c, root)
		}
		g = next
	}
	return g[1:]
}

func rsRemainder(data, gen []byte) []byte {
	rem := make([]byte, len(gen))
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[len(rem)-1] = 0
		if factor != 0 {
			for j, g := range gen {
				rem[j] ^= gfMul(g, factor)
			}
		}
	}
	return rem
}

// encode produces a byte-mode EC-level-M QR matrix for text.
func encode(text string) (*matrix, error) {
	raw := []byte(text)
	ver := 0
	for v := 1; v < len(versions); v++ {
		s := versions[v]
		totalData := s.g1Blocks*s.g1Data + s.g2Blocks*s.g2Data
		overhead := 2 // 4-bit mode + 8-bit count + 4-bit terminator
		if v >= 10 {
			overhead = 3 // 4-bit mode + 16-bit count + 4-bit terminator
		}
		if len(raw) <= totalData-overhead {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, errors.New("qr payload too large")
	}
	spec := versions[ver]
	codewords := buildCodewords(ver, spec, raw)

	m := newMatrix(17 + 4*ver)
	placeFunctionPatterns(m, ver, spec.align)
	placeData(m, codewords)

	bestMask, bestPenalty := 0, int(^uint(0)>>1)
	for mask := range 8 {
		applyMask(m, mask)
		placeFormat(m, mask)
		if p := penalty(m); p < bestPenalty {
			bestPenalty, bestMask = p, mask
		}
		applyMask(m, mask)
	}
	applyMask(m, bestMask)
	placeFormat(m, bestMask)
	return m, nil
}

func buildCodewords(ver int, s versionSpec, raw []byte) []byte {
	totalData := s.g1Blocks*s.g1Data + s.g2Blocks*s.g2Data
	buf := make([]byte, 0, totalData)
	var acc uint32
	var bits int
	push := func(val, n int) {
		acc = (acc << n) | uint32(val)
		bits += n
		for bits >= 8 {
			bits -= 8
			buf = append(buf, byte(acc>>bits))
		}
	}
	push(0b0100, 4) // byte mode
	if ver < 10 {
		push(len(raw), 8)
	} else {
		push(len(raw), 16)
	}
	for _, b := range raw {
		push(int(b), 8)
	}
	if bits > 0 {
		push(0, 8-bits) // terminator + zero-padding to byte boundary
	}
	for i := 0; len(buf) < totalData; i++ {
		if i%2 == 0 {
			buf = append(buf, 0xec)
		} else {
			buf = append(buf, 0x11)
		}
	}

	gen := rsGenerator(s.ecPerBlock)
	nBlocks := s.g1Blocks + s.g2Blocks
	dataBlocks := make([][]byte, 0, nBlocks)
	ecBlocks := make([][]byte, 0, nBlocks)
	off := 0
	for range s.g1Blocks {
		blk := buf[off : off+s.g1Data]
		off += s.g1Data
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, gen))
	}
	for range s.g2Blocks {
		blk := buf[off : off+s.g2Data]
		off += s.g2Data
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, gen))
	}

	out := make([]byte, 0, totalData+nBlocks*s.ecPerBlock)
	maxData := max(s.g1Data, s.g2Data)
	for i := range maxData {
		for _, blk := range dataBlocks {
			if i < len(blk) {
				out = append(out, blk[i])
			}
		}
	}
	for i := range s.ecPerBlock {
		for _, ec := range ecBlocks {
			out = append(out, ec[i])
		}
	}
	return out
}

func placeFunctionPatterns(m *matrix, ver int, align []int) {
	n := m.size
	// Three 7x7 finder patterns with 1-module white separators.
	for _, o := range [][2]int{{0, 0}, {n - 7, 0}, {0, n - 7}} {
		for dy := -1; dy <= 7; dy++ {
			for dx := -1; dx <= 7; dx++ {
				x, y := o[0]+dx, o[1]+dy
				if x < 0 || y < 0 || x >= n || y >= n {
					continue
				}
				dist := max(abs(dx-3), abs(dy-3))
				m.setFn(x, y, dist == 3 || dist <= 1)
			}
		}
	}
	// Timing patterns on row 6 and column 6.
	for i := 8; i < n-8; i++ {
		m.setFn(i, 6, i%2 == 0)
		m.setFn(6, i, i%2 == 0)
	}
	// Alignment patterns (5x5), skipping corners that overlap finders.
	for _, cy := range align {
		for _, cx := range align {
			if (cx <= 8 && cy <= 8) || (cx >= n-9 && cy <= 8) || (cx <= 8 && cy >= n-9) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					dist := max(abs(dx), abs(dy))
					m.setFn(cx+dx, cy+dy, dist == 2 || dist == 0)
				}
			}
		}
	}
	// Reserve format info modules and set the fixed dark module.
	for i := range 9 {
		if i != 6 {
			m.setFn(i, 8, false)
			m.setFn(8, i, false)
		}
	}
	for i := range 8 {
		m.setFn(n-1-i, 8, false)
		m.setFn(8, n-1-i, false)
	}
	m.setFn(8, n-8, true)

	// Version information (versions 7..20), BCH(18,6) with generator 0x1f25.
	if ver >= 7 {
		rem := ver << 12
		for i := 17; i >= 12; i-- {
			if rem&(1<<i) != 0 {
				rem ^= 0x1f25 << (i - 12)
			}
		}
		vbits := (ver << 12) | rem
		for i := range 18 {
			bit := (vbits>>i)&1 != 0
			m.setFn(i/3, n-11+i%3, bit)
			m.setFn(n-11+i%3, i/3, bit)
		}
	}
}

func placeData(m *matrix, codewords []byte) {
	n := m.size
	bitIdx, totalBits := 0, len(codewords)*8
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
				if bitIdx < totalBits {
					m.dark[y*n+x] = (codewords[bitIdx>>3]>>(7-(bitIdx&7)))&1 != 0
					bitIdx++
				}
			}
		}
		up = !up
	}
}

func maskBit(mask, x, y int) bool {
	switch mask {
	case 0:
		return (y+x)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (y+x)%3 == 0
	case 4:
		return (y/2+x/3)%2 == 0
	case 5:
		return (y*x)%2+(y*x)%3 == 0
	case 6:
		return ((y*x)%2+(y*x)%3)%2 == 0
	default:
		return ((y+x)%2+(y*x)%3)%2 == 0
	}
}

func applyMask(m *matrix, mask int) {
	n := m.size
	for y := range n {
		for x := range n {
			if !m.fn[y*n+x] && maskBit(mask, x, y) {
				m.dark[y*n+x] = !m.dark[y*n+x]
			}
		}
	}
}

func placeFormat(m *matrix, mask int) {
	// EC level M = 0b00; BCH(15,5) generator 0x537, XOR mask 0x5412.
	data := mask & 7
	rem := data << 10
	for i := 14; i >= 10; i-- {
		if rem&(1<<i) != 0 {
			rem ^= 0x537 << (i - 10)
		}
	}
	bits := ((data << 10) | rem) ^ 0x5412
	n := m.size
	bit := func(i int) bool { return (bits>>i)&1 != 0 }
	for i := range 6 {
		m.dark[8*n+i] = bit(14 - i)
		m.dark[i*n+8] = bit(i)
	}
	m.dark[8*n+7] = bit(8)
	m.dark[8*n+8] = bit(7)
	m.dark[7*n+8] = bit(6)
	for i := range 7 {
		m.dark[(n-1-i)*n+8] = bit(14 - i)
	}
	for i := range 8 {
		m.dark[8*n+(n-8+i)] = bit(7 - i)
	}
}

func penalty(m *matrix) int {
	n := m.size
	score := 0
	// Rule 1 & Rule 3 across rows and columns.
	scoreLine := func(get func(i int) bool) {
		run := 1
		prev := get(0)
		var hist uint32
		if prev {
			hist = 1
		}
		for i := 1; i < n; i++ {
			cur := get(i)
			if cur == prev {
				run++
				if run == 5 {
					score += 3
				} else if run > 5 {
					score++
				}
			} else {
				run, prev = 1, cur
			}
			hist = (hist << 1) & 0x7ff
			if cur {
				hist |= 1
			}
			// 1:1:3:1:1 with 4 light modules on either side (0b10111010000 or 0b00001011101).
			if i >= 10 && (hist == 0x5d0 || hist == 0x05d) {
				score += 40
			}
		}
	}
	for i := range n {
		row := i
		scoreLine(func(x int) bool { return m.dark[row*n+x] })
		scoreLine(func(y int) bool { return m.dark[y*n+row] })
	}
	// Rule 2: 2x2 blocks of the same color.
	darkCount := 0
	for y := range n {
		for x := range n {
			c := m.dark[y*n+x]
			if c {
				darkCount++
			}
			if y+1 < n && x+1 < n && c == m.dark[y*n+x+1] && c == m.dark[(y+1)*n+x] && c == m.dark[(y+1)*n+x+1] {
				score += 3
			}
		}
	}
	// Rule 4: balance of dark vs light modules.
	pct := (darkCount * 100) / (n * n)
	k := abs(pct-50) / 5
	score += k * 10
	return score
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
