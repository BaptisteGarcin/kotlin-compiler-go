package classpath

import (
	"encoding/binary"
	"math/bits"
	"sync"
)

// inflate decompresses the DEFLATE stream src (RFC 1951) into dst, whose
// length is the stream's uncompressed size, and reports whether src is a
// valid stream of that size. compress/flate reads a stream of any size
// through a window that it then copies from; with the whole input and
// output at hand, a match is copied within dst, once. The caller checks
// the data's CRC.
func inflate(dst, src []byte) bool {
	d := inflaters.Get().(*inflater)
	defer inflaters.Put(d)
	r := bitReader{src: src}
	n := 0
	for {
		r.fill()
		final := r.take(1) == 1
		ok := false
		switch r.take(2) {
		case 0:
			n, ok = r.stored(dst, n)
		case 1:
			t := fixedTables()
			n, ok = r.block(dst, n, &t.lit, &t.dist)
		case 2:
			ok = d.readTables(&r)
			if ok {
				n, ok = r.block(dst, n, &d.lit, &d.dist)
			}
		}
		if !ok || r.over() {
			return false
		}
		if final {
			return n == len(dst)
		}
	}
}

// A bitReader reads src's bits, the lowest of each byte first. Past src's
// end it reads zeros, and over reports it.
type bitReader struct {
	src []byte
	pos int    // of the next byte to load; more than len(src) once zeros were
	buf uint64 // the n bits loaded and not taken, from the lowest
	n   uint
}

// fill loads at least 56 bits.
func (r *bitReader) fill() {
	if r.pos+8 <= len(r.src) {
		r.buf |= binary.LittleEndian.Uint64(r.src[r.pos:]) << r.n
		k := (63 - r.n) >> 3
		r.pos += int(k)
		r.n += k * 8
		return
	}
	for r.n <= 56 {
		if r.pos < len(r.src) {
			r.buf |= uint64(r.src[r.pos]) << r.n
		}
		r.pos++
		r.n += 8
	}
}

// take takes the next k bits, which must be loaded.
func (r *bitReader) take(k uint) uint {
	v := uint(r.buf & (1<<(k&63) - 1))
	r.buf >>= k & 63
	r.n -= k
	return v
}

// over reports whether bits past src's end were taken.
func (r *bitReader) over() bool { return r.pos-int(r.n>>3) > len(r.src) }

// stored copies a block that isn't compressed to dst[n:].
func (r *bitReader) stored(dst []byte, n int) (int, bool) {
	// The block starts at the next whole byte: give back those loaded.
	p := r.pos - int(r.n>>3)
	r.buf, r.n = 0, 0
	if p+4 > len(r.src) {
		return n, false
	}
	size := int(binary.LittleEndian.Uint16(r.src[p:]))
	if size^0xffff != int(binary.LittleEndian.Uint16(r.src[p+2:])) {
		return n, false
	}
	p += 4
	if p+size > len(r.src) || n+size > len(dst) {
		return n, false
	}
	copy(dst[n:], r.src[p:p+size])
	r.pos = p + size
	return n + size, true
}

const (
	maxCode     = 15 // bits of a code at most
	primaryBits = 9
	litCodes    = 288
	distCodes   = 32
)

// A huffman decodes a code. The entry of primary at the next primaryBits
// bits is a symbol<<4 | its code's length, or for longer codes a
// position in secondary <<4 with the bits that index it from there, plus
// long. An entry of 0 is of no code.
type huffman struct {
	primary   [1 << primaryBits]uint32
	secondary []uint32
}

const long = 1 << 31

// build makes h decode the canonical code whose symbols have lengths,
// 0 for those it lacks. It reports whether the code is valid: complete,
// or of a single symbol of one bit, or empty.
func (h *huffman) build(lengths []uint8) bool {
	var count [maxCode + 1]int
	for _, l := range lengths {
		count[l]++
	}
	count[0] = 0
	var next [maxCode + 1]uint32
	code, used, longest := uint32(0), 0, uint(0)
	for l := 1; l <= maxCode; l++ {
		code = (code + uint32(count[l-1])) << 1
		next[l] = code
		if count[l] > 0 {
			used += count[l]
			longest = uint(l)
			if code+uint32(count[l]) > 1<<l {
				return false
			}
		}
	}
	h.primary = [1 << primaryBits]uint32{}
	h.secondary = h.secondary[:0]
	if used == 0 {
		return true // valid if the block has no use for it
	}
	if next[longest]+uint32(count[longest]) != 1<<longest && !(used == 1 && longest == 1) {
		return false
	}
	for sym, l8 := range lengths {
		if l8 == 0 {
			continue
		}
		l := uint(l8)
		c := next[l]
		next[l]++
		rev := uint32(bits.Reverse16(uint16(c)) >> (16 - l))
		e := uint32(sym)<<4 | uint32(l)
		if l <= primaryBits {
			for i := rev; i < 1<<primaryBits; i += 1 << l {
				h.primary[i] = e
			}
			continue
		}
		p := &h.primary[rev&(1<<primaryBits-1)]
		extra := longest - primaryBits
		if *p == 0 {
			start := len(h.secondary)
			for range 1 << extra {
				h.secondary = append(h.secondary, 0)
			}
			*p = long | uint32(start)<<4 | uint32(extra)
		}
		sub := h.secondary[(*p&^long)>>4:]
		for i := rev >> primaryBits; i < 1<<extra; i += 1 << (l - primaryBits) {
			sub[i] = e
		}
	}
	return true
}

// decode takes the next symbol, with at least maxCode bits loaded. It
// returns -1 where the bits are of no code.
func (h *huffman) decode(r *bitReader) int {
	e := h.primary[r.buf&(1<<primaryBits-1)]
	if e&long != 0 {
		e &^= long
		e = h.secondary[uint64(e>>4)+r.buf>>primaryBits&(1<<(e&15)-1)]
	}
	if e == 0 {
		return -1
	}
	r.buf >>= e & 15
	r.n -= uint(e & 15)
	return int(e >> 4)
}

// The base and the number of extra bits of the match lengths' symbols,
// from 257, and of the distances'.
var (
	lengthBase  = [...]uint16{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258}
	lengthExtra = [...]uint8{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
	distBase    = [...]uint16{1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193, 257, 385, 513, 769, 1025, 1537, 2049, 3073, 4097, 6145, 8193, 12289, 16385, 24577}
	distExtra   = [...]uint8{0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13}
)

// block decodes a compressed block to dst[n:].
func (r *bitReader) block(dst []byte, n int, lit, dist *huffman) (int, bool) {
	for {
		// A match takes at most 15+5+15+13 bits, and fill loads 56.
		r.fill()
		sym := lit.decode(r)
		for sym >= 0 && sym < 256 {
			if n >= len(dst) {
				return n, false
			}
			dst[n] = byte(sym)
			n++
			if r.n < 48 {
				r.fill()
			}
			sym = lit.decode(r)
		}
		if sym == 256 {
			return n, true
		}
		sym -= 257
		if sym < 0 || sym >= len(lengthBase) {
			return n, false
		}
		size := int(lengthBase[sym]) + int(r.take(uint(lengthExtra[sym])))
		d := dist.decode(r)
		if d < 0 || d >= len(distBase) {
			return n, false
		}
		from := n - int(distBase[d]) - int(r.take(uint(distExtra[d])))
		if from < 0 || size > len(dst)-n || r.over() {
			return n, false
		}
		end := n + size
		if n-from >= size {
			copy(dst[n:end], dst[from:])
			n = end
			continue
		}
		// The match overlaps what it writes: it repeats dst[from:n].
		for n < end {
			n += copy(dst[n:end], dst[from:n])
		}
	}
}

// An inflater holds the tables of a block with codes of its own.
type inflater struct {
	lit, dist, codes huffman
	lengths          [litCodes + distCodes]uint8
}

var inflaters = sync.Pool{New: func() any { return new(inflater) }}

// codeOrder is the order in which the lengths of the code of the code
// lengths come.
var codeOrder = [...]uint8{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}

// readTables reads the codes at the start of a block.
func (d *inflater) readTables(r *bitReader) bool {
	r.fill()
	nlit := int(r.take(5)) + 257
	ndist := int(r.take(5)) + 1
	ncode := int(r.take(4)) + 4
	if nlit > 286 || ndist > 30 {
		return false
	}
	lengths := d.lengths[:19]
	clear(lengths)
	for _, i := range codeOrder[:ncode] {
		if r.n < 3 {
			r.fill()
		}
		lengths[i] = uint8(r.take(3))
	}
	if !d.codes.build(lengths) {
		return false
	}
	lengths = d.lengths[:nlit+ndist]
	for i := 0; i < len(lengths); {
		r.fill()
		sym := d.codes.decode(r)
		if sym < 0 || r.over() {
			return false
		}
		if sym < 16 {
			lengths[i] = uint8(sym)
			i++
			continue
		}
		var l uint8
		var repeat int
		switch sym {
		case 16:
			if i == 0 {
				return false
			}
			l, repeat = lengths[i-1], 3+int(r.take(2))
		case 17:
			repeat = 3 + int(r.take(3))
		case 18:
			repeat = 11 + int(r.take(7))
		}
		if i+repeat > len(lengths) {
			return false
		}
		for range repeat {
			lengths[i] = l
			i++
		}
	}
	return d.lit.build(lengths[:nlit]) && d.dist.build(lengths[nlit:])
}

// fixedTables returns the codes of the blocks that don't bring theirs.
var fixedTables = sync.OnceValue(func() *inflater {
	d := new(inflater)
	l := d.lengths[:]
	for i := range l {
		switch {
		case i < 144:
			l[i] = 8
		case i < 256:
			l[i] = 9
		case i < 280:
			l[i] = 7
		case i < litCodes:
			l[i] = 8
		default:
			l[i] = 5
		}
	}
	d.lit.build(l[:litCodes])
	d.dist.build(l[litCodes:])
	return d
})
