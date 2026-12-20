// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME fq_band_bits and fq_huff_bits_ex, and from LAME
// takehiro.c. Copyright (c) 1999-2005 Takehiro Tominaga.

package flame

import "math/bits"

type huffBook struct {
	lengths []uint8
	codes   []uint16
	width   int
	linbits int
}

// huffBooks is indexed by the table number in the bitstream. Entries 32 and
// 33 are the two books for groups of four lines.
var huffBooks = func() (b [34]huffBook) {
	set := func(i int, lengths []uint8, codes []uint16) {
		w := 1
		for w*w < len(lengths) {
			w++
		}
		b[i] = huffBook{lengths: lengths, codes: codes, width: w}
	}
	set(1, huffLen1, huffCode1)
	set(2, huffLen2, huffCode2)
	set(3, huffLen3, huffCode3)
	set(5, huffLen5, huffCode5)
	set(6, huffLen6, huffCode6)
	set(7, huffLen7, huffCode7)
	set(8, huffLen8, huffCode8)
	set(9, huffLen9, huffCode9)
	set(10, huffLen10, huffCode10)
	set(11, huffLen11, huffCode11)
	set(12, huffLen12, huffCode12)
	set(13, huffLen13, huffCode13)
	set(15, huffLen15, huffCode15)
	for i, n := range []int{1, 2, 3, 4, 6, 8, 10, 13, 4, 5, 6, 7, 8, 9, 11, 13} {
		if i < 8 {
			set(16+i, huffLen16, huffCode16)
		} else {
			set(16+i, huffLen24, huffCode24)
		}
		b[16+i].linbits = n
	}
	set(32, huffLen32, huffCode32)
	set(33, huffLen33, huffCode33)
	return b
}()

// packedBook scores up to three books with one lookup. Each 16-bit lane
// holds a length. The third lane of the escape books counts the escapes.
type packedBook [256]uint64

func packBooks(width int, a, b, c []uint8) (out packedBook) {
	for i := range a {
		x, y := i/width, i%width
		var third uint64
		if c != nil {
			third = uint64(c[i])
		} else {
			if x == 15 {
				third++
			}
			if y == 15 {
				third++
			}
		}
		out[16*x+y] = uint64(a[i]) | uint64(b[i])<<16 | third<<32
	}
	return out
}

// Families group the books that can hold the same maximum. Family 0 is for
// silence. The first book fills unused lanes. Book 14 stands for book 16
// with one escape bit.
const escapeFamily = 7

var (
	families = [8]packedBook{
		1: packBooks(2, huffLen1, huffLen1, huffLen1),
		2: packBooks(3, huffLen2, huffLen3, huffLen2),
		3: packBooks(4, huffLen5, huffLen6, huffLen5),
		4: packBooks(6, huffLen7, huffLen8, huffLen9),
		5: packBooks(8, huffLen10, huffLen11, huffLen12),
		6: packBooks(16, huffLen13, huffLen14, huffLen15),
		7: packBooks(16, huffLen16, huffLen24, nil),
	}
	familyBooks = [7][3]int{{}, {1, 1, 1}, {2, 3, 2}, {5, 6, 5}, {7, 8, 9}, {10, 11, 12}, {13, 16, 15}}
	familyIndex = [17]uint8{0, 1, 2, 3, 4, 4, 5, 5, 6, 6, 6, 6, 6, 6, 6, 6, 7}
)

func huffFamily(peak int) int { return int(familyIndex[min(uint(peak), 16)]) }

// escapeWidth holds the first two books with enough escape bits.
type escapeWidth struct{ i, j, li, lj int }

var escapeWidths = func() (out [17]escapeWidth) {
	i, j := 16, 24
	for need := 1; need <= 13; need++ {
		for huffBooks[i].linbits < need {
			i++
		}
		for huffBooks[j].linbits < need {
			j++
		}
		out[need] = escapeWidth{i, j, huffBooks[i].linbits, huffBooks[j].linbits}
	}
	return out
}()

// tableChoice is the cheapest book for a run of lines.
type tableChoice struct{ bits, table int }

func (c tableChoice) or(table, bits int) tableChoice {
	if bits < c.bits {
		return tableChoice{bits, table}
	}
	return c
}

func chooseTable(sum uint64, family, need int) tableChoice {
	a, b, c := int(uint16(sum)), int(uint16(sum>>16)), int(sum>>32)
	if family == escapeFamily {
		e := &escapeWidths[need]
		return tableChoice{a + c*e.li, e.i}.or(e.j, b+c*e.lj)
	}
	ids := &familyBooks[family]
	return tableChoice{a, ids[0]}.or(ids[1], b).or(ids[2], c)
}

// escapeNeed returns the number of escape bits that a maximum requires.
func escapeNeed(peak int) int {
	if peak < 16 {
		return 0
	}
	return bits.Len(uint(peak - 15))
}

func peakOf(x []uint16) int {
	var m uint16
	for _, v := range x {
		m = max(m, v)
	}
	return int(m)
}

// selectTable finds the cheapest book for pairs of magnitudes.
func selectTable(x []uint16) tableChoice {
	peak := peakOf(x)
	if peak == 0 {
		return tableChoice{}
	}
	family := huffFamily(peak)
	book := &families[family]
	var sum uint64
	for i := 0; i+1 < len(x); i += 2 {
		sum += book[uint8(min(x[i], 15)<<4|min(x[i+1], 15))]
	}
	return chooseTable(sum, family, escapeNeed(peak))
}

var quadCosts = func() (out [16]uint32) {
	for i := range out {
		out[i] = uint32(huffLen32[i]) | uint32(huffLen33[i])<<16
	}
	return out
}()

// countQuads finds the cheaper book for groups of four binary lines. The
// length of x is a multiple of four.
func countQuads(x []uint16) tableChoice {
	var sum uint32
	for ; len(x) >= 4; x = x[4:] {
		sum += quadCosts[(x[0]<<3|x[1]<<2|x[2]<<1|x[3])&15]
	}
	a, b := int(uint16(sum)), int(sum>>16)
	if b < a {
		return tableChoice{b, 1}
	}
	return tableChoice{a, 0}
}

// The small books score four magnitudes of at most two with one lookup. The
// index has two bits per line. For binary lines the lanes compare book 1
// with the two books for groups of four, and the last lane counts ones. The
// half books score a final pair, which counts as half of a padded group.
var (
	binaryBook      = smallBook(true, false)
	binaryHalfBook  = smallBook(true, true)
	ternaryBook     = smallBook(false, false)
	ternaryHalfBook = smallBook(false, true)
)

func smallBook(binary, half bool) (out packedBook) {
	for i := range out {
		a, b, c, d := i>>6, i>>4&3, i>>2&3, i&3
		if !binary {
			if a < 3 && b < 3 && c < 3 && d < 3 {
				out[i] = families[2][16*a+b]
				if !half {
					out[i] += families[2][16*c+d]
				}
			}
			continue
		}
		if a|b|c|d > 1 {
			continue
		}
		p := 8*a + 4*b + 2*c + d
		pairs, x, y := uint64(huffLen1[2*a+b]), uint64(huffLen32[p]), uint64(huffLen33[p])
		if half {
			x, y = (x+1)/2, (y+1)/2
		} else {
			pairs += uint64(huffLen1[2*c+d])
		}
		out[i] = pairs | x<<16 | y<<32 | uint64(bits.OnesCount(uint(p)))<<48
	}
	return out
}

// regionDivisions gives the initial split positions of LAME in bands.
var regionDivisions = [23][2]int{
	{0, 0}, {0, 0}, {0, 0}, {0, 0}, {0, 0}, {0, 1}, {1, 1}, {1, 1},
	{1, 2}, {2, 2}, {2, 3}, {2, 3}, {3, 4}, {3, 4}, {3, 4}, {4, 5},
	{4, 5}, {4, 6}, {5, 6}, {5, 6}, {5, 7}, {6, 7}, {6, 7},
}

// huffLayout describes how a spectrum is divided between the books. The
// ends are line indexes.
type huffLayout struct {
	bits        int
	ends        [3]int
	tables      [3]int
	regions     [2]int
	regionBits  [3]int
	count1End   int
	count1Table int
}

// layoutSuffix is the part of a layout from the third region onwards.
type layoutSuffix struct {
	last, tail tableChoice
	big, end   int
}

func (s *layoutSuffix) layout(first, second tableChoice, splits, regions [2]int) huffLayout {
	return huffLayout{
		bits:        first.bits + second.bits + s.last.bits + s.tail.bits,
		ends:        [3]int{splits[0], splits[1], s.big},
		tables:      [3]int{first.table, second.table, s.last.table},
		regionBits:  [3]int{first.bits, second.bits, s.last.bits},
		regions:     regions,
		count1End:   s.end,
		count1Table: s.tail.table,
	}
}

// regionRule orders the maxima of bands by family and then by the number of
// escape bits. The rule of a region is the largest rule of its bands.
// The family is in the high byte, so that the comparison of two rules is a
// comparison of integers.
type regionRule uint32

func newRegionRule(peak int) regionRule {
	return regionRule(huffFamily(peak)<<8 | escapeNeed(peak))
}

func (r regionRule) family() int { return int(r >> 8 & 7) }
func (r regionRule) need() int   { return int(r & 15) }

func (r regionRule) bits(sum uint64) int {
	a, b, c := int(uint16(sum)), int(uint16(sum>>16)), int(sum>>32)
	if r.family() == escapeFamily {
		e := &escapeWidths[r.need()]
		return min(a+c*e.li, b+c*e.lj)
	}
	return min(a, b, c)
}

func (r regionRule) choose(sum uint64) tableChoice {
	return chooseTable(sum, r.family(), r.need())
}

// regionCosts holds the running cost of every family at each band edge. A
// sum for a family that cannot hold a band is wrong, but it cancels in the
// difference between two later edges.
type regionCosts struct {
	rules [22]regionRule
	sums  [23][8]uint64
}

// The words of regionWords hold the costs of all seven families. The first
// and last word have narrower lanes, which fit the sum over a granule.
var regionWords = func() (out [256][4]uint64) {
	for i := range out {
		one, two, three := families[1][i], families[2][i], families[3][i]
		large, escape := families[6][i], families[7][i]
		out[i][0] = one&65535 | two&65535<<12 | two>>16&65535<<24 |
			three&65535<<36 | three>>16&65535<<48
		out[i][1] = families[4][i]
		out[i][2] = families[5][i]
		out[i][3] = escape&65535 | escape>>16&65535<<13 | escape>>32<<26 |
			large&65535<<36 | large>>32<<49
	}
	return out
}()

func (c *regionCosts) init(x []uint16, edges []int) {
	var t0, t1, t2, t3 uint64
	c.sums[0] = [8]uint64{}
	for i := range len(edges) - 1 {
		band := x[edges[i]:min(edges[i+1], len(x))]
		var peak uint16
		for ; len(band) >= 2; band = band[2:] {
			a, b := band[0], band[1]
			peak = max(peak, a, b)
			w := &regionWords[uint8(min(a, 15)<<4|min(b, 15))]
			t0 += w[0]
			t1 += w[1]
			t2 += w[2]
			t3 += w[3]
		}
		c.rules[i] = newRegionRule(int(peak))
		s := &c.sums[i+1]
		s[0] = 0
		s[1] = (t0 & 4095) * 0x000100010001
		s[2] = t0>>12&4095 | t0>>24&4095<<16 | t0>>12&4095<<32
		s[3] = t0>>36&4095 | t0>>48<<16 | t0>>36&4095<<32
		s[4], s[5] = t1, t2
		a, b, ext := t3&8191, t3>>13&8191, t3>>26&1023
		s[6] = t3>>36&8191 | (a+ext)<<16 | t3>>49<<32
		s[7] = a | b<<16 | ext<<32
	}
}

func (c *regionCosts) sum(start, end, family int) uint64 {
	return c.sums[end][family&7] - c.sums[start][family&7]
}

func (c *regionCosts) bits(start, end int, r regionRule) int {
	return r.bits(c.sum(start, end, r.family()))
}

// rule returns the largest rule of a range of bands.
func (c *regionCosts) rule(start, end int) regionRule {
	var r regionRule
	for _, o := range c.rules[start:end] {
		r = max(r, o)
	}
	return r
}

// findLayout searches the regions of a spectrum of magnitudes up to 8206.
func findLayout(x *[576]uint16, block blockType, edges []int) huffLayout {
	end := 576
	for end > 0 && x[end-2]|x[end-1] == 0 {
		end -= 2
	}
	if end == 0 {
		return huffLayout{}
	}
	big := end
	for big >= 4 && x[big-4]|x[big-3]|x[big-2]|x[big-1] <= 1 {
		big -= 4
	}
	best := layoutAt(x, block, edges, big, end)
	if block != blockLong || end-big < 24 {
		return best
	}
	// A region that uses table zero can skip a silent gap without cost. Try
	// to end the pairs just before sparse high-frequency lines.
	b := 0
	for b < len(edges) && edges[b] < big {
		b++
	}
	start, tried := -1, 0
	for ; b+1 < len(edges); b++ {
		lo := edges[b]
		if lo >= end {
			break
		}
		first := lo
		for first < edges[b+1] && x[first] == 0 {
			first++
		}
		if first == edges[b+1] {
			if start < 0 {
				start = lo
			}
			continue
		}
		if start < 0 {
			continue
		}
		split := first &^ 1
		aligned := end + (end-split)&2
		if split-start >= 16 && aligned <= 576 {
			if other := layoutAt(x, block, edges, split, aligned); other.bits < best.bits {
				best = other
			}
			if tried++; tried == 3 {
				break
			}
		}
		start = -1
	}
	return best
}

func layoutAt(x *[576]uint16, block blockType, edges []int, big, end int) huffLayout {
	normal := layoutSuffix{big: big, end: end, tail: countQuads(x[big:end])}
	if big == 0 {
		return huffLayout{bits: normal.tail.bits, count1End: end, count1Table: normal.tail.table}
	}
	// Try to move one more pair into the groups of four, with two zeros.
	var alternate layoutSuffix
	hasAlternate := end < 576 && x[end-2]|x[end-1] != 0 && x[big-2] <= 1 && x[big-1] <= 1
	if hasAlternate {
		alternate = layoutSuffix{big: big - 2, end: end + 2, tail: countQuads(x[big-2 : end+2])}
	}
	if block != blockLong {
		switched := func(s *layoutSuffix) huffLayout {
			split := min(s.big, 36)
			return s.layout(selectTable(x[:split]), selectTable(x[split:s.big]), [2]int{split, s.big}, [2]int{})
		}
		best := switched(&normal)
		if hasAlternate {
			if other := switched(&alternate); other.bits < best.bits {
				// LAME keeps the original table in an unused region.
				if alternate.big == 0 {
					other.tables[0] = best.tables[0]
				}
				if alternate.big <= 36 {
					other.tables[1] = best.tables[1]
				}
				best = other
			}
		}
		return best
	}
	// Start from LAME's default split, reduced to stay inside the pairs.
	n := 0
	for edges[n] < big {
		n++
	}
	full := n
	if edges[n] != big {
		full--
	}
	i := regionDivisions[n][0] + 1
	if full >= 1 {
		i = min(i, full)
	}
	j := i + regionDivisions[n][1] + 1
	if full > i {
		j = min(j, full)
	}
	first, second := min(edges[i], big), min(edges[j], big)
	if n <= 2 {
		return normal.layout(selectTable(x[:first]), selectTable(x[first:second]),
			[2]int{first, second}, [2]int{i - 1, j - i - 1})
	}
	var costs regionCosts
	costs.init(x[:big], edges[:n+1])
	lastPair := uint8(min(x[big-2], 15)<<4 | min(x[big-1], 15))
	best := normal.tail.bits
	var tailBits [23]int
	var shifted [23]bool
	var minTail [24]int
	minTail[n] = 1 << 30
	var rule regionRule
	for k := n - 1; k >= 2; k-- {
		rule = max(rule, costs.rules[k])
		sum := costs.sum(k, n, rule.family())
		bits := rule.bits(sum) + normal.tail.bits
		// Ties keep the initial split with the tail that is not shifted.
		if k == j {
			best = bits
		}
		if hasAlternate && edges[k] < alternate.big {
			removed := families[rule.family()][lastPair]
			if other := rule.bits(sum-removed) + alternate.tail.bits; other < bits {
				shifted[k] = true
				bits = other
			}
		}
		tailBits[k] = bits
		minTail[k] = min(bits, minTail[k+1])
	}
	firstRule, secondRule := costs.rule(0, i), costs.rule(i, j)
	best += costs.bits(0, i, firstRule) + costs.bits(i, j, secondRule)
	wi, wj, wr, ws, alt := i, j, firstRule, secondRule, false
	// The pruning and the order of ties are those of FLAME. The cost of the
	// tail is not always monotone, so an exhaustive search could differ.
	var prefixRule regionRule
	for i := 1; i < min(n-1, 17); i++ {
		prefixRule = max(prefixRule, costs.rules[i-1])
		prefix := costs.bits(0, i, prefixRule)
		if prefix+minTail[n-1] >= best {
			break
		}
		last := min(i+8, n-1)
		if prefix+minTail[last] >= best {
			continue
		}
		var middleRule regionRule
		for j := i + 1; j <= last; j++ {
			middleRule = max(middleRule, costs.rules[j-1])
			middle := costs.bits(i, j, middleRule)
			if prefix+middle+minTail[last] >= best {
				break
			}
			if bits := prefix + middle + tailBits[j]; bits < best {
				best = bits
				wi, wj, wr, ws, alt = i, j, prefixRule, middleRule, shifted[j]
			}
		}
	}
	suffix := normal
	if alt {
		suffix = alternate
	}
	if wj < n {
		r := costs.rule(wj, n)
		sum := costs.sum(wj, n, r.family())
		if alt {
			sum -= families[r.family()][lastPair]
		}
		suffix.last = r.choose(sum)
	}
	return suffix.layout(
		wr.choose(costs.sum(0, wi, wr.family())), ws.choose(costs.sum(wi, wj, ws.family())),
		[2]int{min(edges[wi], big), min(edges[wj], big)}, [2]int{wi - 1, wj - wi - 1})
}

// tailCost prices a binary edit behind the pairs. It reports false when the
// edit changes the alignment, which requires a full search.
func (l *huffLayout) tailCost(x *[576]uint16, changedEnd int) (int, bool) {
	big := l.ends[2]
	if big != 0 && x[big-2]|x[big-1] <= 1 {
		return 0, false
	}
	end := max(changedEnd, l.count1End)
	for end > big && x[end-2]|x[end-1] == 0 {
		end -= 2
	}
	if (end-big)%4 != 0 {
		return 0, false
	}
	return l.regionBits[0] + l.regionBits[1] + l.regionBits[2] + countQuads(x[big:end]).bits, true
}

// fixedCost prices an edit of one long band with fixed region boundaries.
func (l *huffLayout) fixedCost(x *[576]uint16, bandEnd int) int {
	i := 0
	for l.ends[i] < bandEnd {
		i++
	}
	start := 0
	if i > 0 {
		start = l.ends[i-1]
	}
	return l.bits - l.regionBits[i] + selectTable(x[start:l.ends[i]]).bits
}
