// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME fq_set_lambda, fqi_search and fq_realize.

package flame

import "math"

var preemphasis = [22]int{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 3, 3, 3, 2, 0}

// scaleWidths gives the two scalefactor widths of each compression index.
var scaleWidths = [16][2]int{
	{0, 0}, {0, 1}, {0, 2}, {0, 3}, {3, 0}, {1, 1}, {1, 2}, {1, 3},
	{2, 1}, {2, 2}, {2, 3}, {3, 1}, {3, 2}, {3, 3}, {4, 2}, {4, 3},
}

func scaleBits(short bool, comp int) int {
	w := scaleWidths[comp]
	if short {
		return 18 * (w[0] + w[1])
	}
	return 11*w[0] + 10*w[1]
}

// scaleLayout returns the number of scalefactors and the size of the first
// of the two groups.
func scaleLayout(short bool) (count, split int) {
	if short {
		return 36, 18
	}
	return 21, 11
}

// quantizedUnit is the coded form of one channel in one granule.
type quantizedUnit struct {
	block            blockType
	globalGain       uint8
	scale            bool
	preflag          bool
	subblockGain     [3]uint8
	compress         uint8
	scalefactors     [maxBands]uint8
	scalefactorCount int
	lines            [576]int16
	distortion       float32
	bits             int
}

type quantizedFrame struct {
	units      [4]quantizedUnit
	layouts    [4]huffLayout
	count      int
	bits       int
	distortion float32
	price      float64
}

func (q *quantizedFrame) total() {
	q.bits, q.distortion = 0, 0
	for i := range q.count {
		q.bits += q.units[i].bits
		q.distortion += q.units[i].distortion
	}
}

const (
	longLanes  = 16
	shortLanes = 72
	// Sixteen scalefactors at a distance of four span 60 more steps.
	priceWidth = shortLanes + 15*4
)

// laneSums is indexed by the scale, the scalefactor width and the gain.
type laneSums [2][5][shortLanes]float32

// priceRow holds the cost of every step of a band at one price.
type priceRow struct {
	zero, active int
	costs        [maxSteps]float32
	// optimum is the exponent of the best step. It is valid when coded is
	// set. Otherwise silence is the best choice.
	optimum int
	coded   bool
}

func (r *priceRow) price(t *bandTable, lambda float32) {
	none := t.cost(0, lambda)
	r.zero, r.active = t.zero, t.active
	r.costs[0] = none
	r.coded = false
	if t.active == 1 {
		return
	}
	lp, delta := lambda, float32(0)
	if t.metric.penalty != 0 && lambda > t.cap {
		lp, delta = t.cap, lambda-t.cap
	}
	// Silence replaces any step that does not cost less.
	n, costs := t.candidates.len()-1, r.costs[1:t.active]
	all := t.candidates.slice(1, n+1)
	if n == len(costs) {
		priceCandidates(&all, lp, delta, none, costs)
	} else {
		var buffer [3 * maxSteps]float32
		priceCandidates(&all, lp, delta, none, buffer[:n])
		for k := range costs {
			costs[k] = none
		}
		for i, s := range all.selections {
			k := s.k & (maxSteps - 1)
			r.costs[k] = min(r.costs[k], buffer[i])
		}
	}
	best := none
	for _, v := range costs {
		best = min(best, v)
	}
	if best < none {
		step := 0
		for costs[step] != best {
			step++
		}
		r.optimum, r.coded = r.zero-step-1, true
	}
}

// priceCandidatesGo computes the cost of each candidate, up to the cost none.
func priceCandidatesGo(c *candidates, lp, delta, none float32, costs []float32) {
	distortion, penalty, bits := c.distortion[:len(costs)], c.penalty[:len(costs)], c.bits[:len(costs)]
	for i := range costs {
		costs[i] = min(none, fma32(lp, bits[i]+penalty[i], fma32(delta, bits[i], distortion[i])))
	}
}

// cheapest returns the first of the cheapest candidates of a step.
func (t *bandTable) cheapest(k int, lambda float32) int {
	if k == 0 {
		return 0
	}
	best := int(t.ends[k-1])
	for i := best + 1; i < int(t.ends[k]); i++ {
		if t.cost(i, lambda) < t.cost(best, lambda) {
			best = i
		}
	}
	return best
}

// index returns the step for an exponent, or 0 for silence.
func (r *priceRow) index(s int) int {
	if k := r.zero - s; k > 0 && k < r.active {
		return k
	}
	return 0
}

// accumulate adds the cost of the band to the sums for every gain and every
// scalefactor width below levels. The minimum over 2^l scalefactors comes
// from two minima over half as many. A pre value above zero shifts the gains
// by the preemphasis of the band in the second set of sums.
func (r *priceRow) accumulate(top, lanes, levels int, sums, emphasized *laneSums, pre int) {
	if r.active == 1 {
		return
	}
	none := r.costs[0]
	if !r.coded {
		// A uniform cost still affects the rounding of later sums.
		for scale := range 2 {
			for level := range levels {
				addConstant(sums[scale][level][:lanes], none)
				if emphasized != nil {
					addConstant(emphasized[scale][level][:lanes], none)
				}
			}
		}
		return
	}
	padded := lanes
	if emphasized != nil {
		padded += 3 * 4
	}
	width := 1 << (levels - 1)
	length := padded + 4*(width-1)
	var buffer [2][priceWidth]float32
	prices, next := buffer[0][:length], buffer[1][:length]
	for i := range prices {
		prices[i] = none
	}
	offset := r.zero - top
	src, dst := max(offset, 0), max(-offset, 0)
	if src < r.active && dst < length {
		copy(prices[dst:], r.costs[src:r.active])
	}
	for scale := range 2 {
		addRow(sums[scale][0][:lanes], prices)
		if emphasized != nil {
			addRow(emphasized[scale][0][:lanes], prices[pre*(2<<scale):])
		}
	}
	for level := 1; level < levels; level++ {
		addPairMin(sums[0][level][:lanes], prices, prices[2:])
		if emphasized != nil {
			addPairMin(emphasized[0][level][:lanes], prices[2*pre:], prices[2*pre+2:])
		}
		shift := 4 << (level - 1)
		n := padded + 4*(width-1<<level)
		pairMin(next[:n], prices, prices[shift:])
		prices, next = next, prices
		addRow(sums[1][level][:lanes], prices)
		if emphasized != nil {
			addRow(emphasized[1][level][:lanes], prices[4*pre:])
		}
	}
}

func addConstant(dst []float32, v float32) {
	for i := range dst {
		dst[i] += v
	}
}

func addRowGo(dst, src []float32) {
	src = src[:len(dst)]
	for i, v := range src {
		dst[i] += v
	}
}

func addPairMinGo(dst, a, b []float32) {
	a, b = a[:len(dst)], b[:len(dst)]
	for i := range dst {
		dst[i] += min(a[i], b[i])
	}
}

func pairMinGo(dst, a, b []float32) {
	a, b = a[:len(dst)], b[:len(dst)]
	for i := range dst {
		dst[i] = min(a[i], b[i])
	}
}

// gainChoice is a set of scalefactor parameters for a unit.
type gainChoice struct {
	gain, scale int
	pre         bool
	sub         [3]uint8
	comp        int
}

func (c *gainChoice) base(b int) int {
	s := c.gain - 8*int(c.sub[b%3])
	if c.pre {
		s -= preemphasis[b] * (2 << c.scale)
	}
	return s
}

// gainSearch tries up to fifteen gains below top.
type gainSearch struct {
	top, count int
	penalty    [16]float32
	best       gainChoice
	cost       float32
}

// winner finds the best lane and compression index of a cost matrix. The
// argument best holds the lowest cost of each lane with its penalty. Ties
// prefer the lower gain, then the lower index.
func (g *gainSearch) winner(scale int, costs *[16][longLanes]float32, best *[longLanes]float32) (lane, comp int, ok bool) {
	// A gain of 255 is not available with the larger scale.
	start := 0
	if g.top == 255 && scale == 1 {
		start = 1
	}
	for i := g.count - 1; i >= start; i-- {
		if best[i] < g.cost {
			g.cost = best[i]
			lane, ok = i, true
		}
	}
	if !ok {
		return 0, 0, false
	}
	for comp = 0; comp < 15; comp++ {
		if costs[comp][lane]+g.penalty[comp] == g.cost {
			break
		}
	}
	return lane, comp, true
}

var infinite = func() (out [longLanes]float32) {
	for i := range out {
		out[i] = float32(math.Inf(1))
	}
	return out
}()

// combineCostsGo adds the costs of three groups of bands, and updates the
// lowest cost of each lane with the penalty.
func combineCostsGo(a, b, c *[longLanes]float32, penalty float32, costs, best *[longLanes]float32) {
	for i := range costs {
		v := a[i] + b[i] + c[i]
		costs[i] = v
		best[i] = min(best[i], v+penalty)
	}
}

func (g *gainSearch) long(rows []priceRow) {
	var first, second, emphasized, last laneSums
	for i := range 11 {
		rows[i].accumulate(g.top, longLanes, 5, &first, nil, 0)
	}
	for i := 11; i < 21; i++ {
		rows[i].accumulate(g.top, longLanes, 4, &second, &emphasized, preemphasis[i])
	}
	if len(rows) > 21 {
		rows[21].accumulate(g.top, longLanes, 1, &last, nil, 0)
	}
	var costs [16][longLanes]float32
	for scale := range 2 {
		for _, high := range [2]*laneSums{&second, &emphasized} {
			best := infinite
			for comp, w := range scaleWidths {
				a, b, c := &first[scale][w[0]], &high[scale][w[1]], &last[scale][0]
				combineCosts((*[longLanes]float32)(a[:]), (*[longLanes]float32)(b[:]), (*[longLanes]float32)(c[:]),
					g.penalty[comp], &costs[comp], &best)
			}
			if lane, comp, ok := g.winner(scale, &costs, &best); ok {
				g.best = gainChoice{gain: g.top - lane, scale: scale, pre: high == &emphasized, comp: comp}
			}
		}
	}
}

func (g *gainSearch) short(rows []priceRow) {
	var costs [2][16][longLanes]float32
	var sub [3][2][16][longLanes]uint8
	for w := range 3 {
		var first, second, last laneSums
		for i := w; i < 18; i += 3 {
			rows[i].accumulate(g.top, shortLanes, 5, &first, nil, 0)
		}
		for i := 18 + w; i < 36; i += 3 {
			rows[i].accumulate(g.top, shortLanes, 4, &second, nil, 0)
		}
		if len(rows) > 36 {
			rows[36+w].accumulate(g.top, shortLanes, 1, &last, nil, 0)
		}
		for scale := range 2 {
			for comp, width := range scaleWidths {
				a, b, c := &first[scale][width[0]], &second[scale][width[1]], &last[scale][0]
				addWindow(a, b, c, &costs[scale][comp], &sub[w][scale][comp])
			}
		}
	}
	for scale := range 2 {
		best := costs[scale][0]
		for c := 1; c < 16; c++ {
			for i, v := range costs[scale][c] {
				best[i] = min(best[i], v+g.penalty[c])
			}
		}
		if lane, comp, ok := g.winner(scale, &costs[scale], &best); ok {
			g.best = gainChoice{gain: g.top - lane, scale: scale, comp: comp}
			for w := range 3 {
				g.best.sub[w] = sub[w][scale][comp][lane]
			}
		}
	}
}

// addWindow finds the best of eight subblock gains for each global gain. The
// gains i and i+8 share seven of them. Ties prefer the smaller gain.
func addWindow(a, b, c *[shortLanes]float32, costs *[longLanes]float32, sub *[longLanes]uint8) {
	var total [shortLanes]float32
	for i := range total {
		total[i] = a[i] + b[i] + c[i]
	}
	for i := range 8 {
		middle, index := total[8+i], uint8(1)
		for g := 2; g < 8; g++ {
			if v := total[g*8+i]; v < middle {
				middle, index = v, uint8(g)
			}
		}
		left, right := total[i], total[64+i]
		if middle < left {
			sub[i] = index
		}
		sub[8+i] = index - 1
		if right < middle {
			sub[8+i] = 7
		}
		costs[i] += min(left, middle)
		costs[8+i] += min(middle, right)
	}
}

func searchGains(rows []priceRow, short bool, lambda float32) gainChoice {
	center, found := 0, false
	for i := range rows {
		if rows[i].coded && (!found || rows[i].optimum > center) {
			center, found = rows[i].optimum, true
		}
	}
	g := gainSearch{best: gainChoice{gain: 210}, cost: float32(math.Inf(1))}
	g.top = min(center+4, 255)
	bottom := max(center-10, 0)
	if !found || bottom > g.top {
		return g.best
	}
	g.count = g.top - bottom + 1
	for i := range g.penalty {
		g.penalty[i] = float32(lambda * float32(scaleBits(short, i)))
	}
	if short {
		g.short(rows)
	} else {
		g.long(rows)
	}
	return g.best
}

// trialUnit is a set of parameters before the exact count of its bits.
type trialUnit struct {
	choice       gainChoice
	scalefactors [maxBands]uint8
	selections   [maxBands]selection
	distortion   float32
	bits         int
}

type trialFrame struct {
	units      [4]trialUnit
	count      int
	distortion float32
	price      float64
}

func (u *unitTable) trial(lambda float32, scratch *[maxBands]priceRow, out *trialUnit) {
	bands := u.bands()
	rows := scratch[:len(bands)]
	for i := range rows {
		rows[i].price(&bands[i], lambda)
	}
	short := u.block == blockShort
	count, split := scaleLayout(short)
	*out = trialUnit{choice: searchGains(rows, short, lambda)}
	out.bits = scaleBits(short, out.choice.comp)
	widths := scaleWidths[out.choice.comp]
	for b := range rows {
		row := &rows[b]
		width := 0
		if b < split {
			width = widths[0]
		} else if b < count {
			width = widths[1]
		}
		k := 0
		if row.coded {
			base := out.choice.base(b)
			cost := row.costs[0]
			for sf := range 1 << width {
				if j := row.index(base - (2<<out.choice.scale)*sf); row.costs[j] < cost {
					k, cost = j, row.costs[j]
					out.scalefactors[b] = uint8(sf)
				}
			}
		}
		i, c := bands[b].cheapest(k, lambda), &bands[b].candidates
		out.selections[b] = c.selections[i]
		out.distortion += c.distortion[i]
		out.bits += int(c.bits[i])
	}
}

// trialAt selects parameters at a price and estimates their cost.
func (f *quantFrame) trialAt(price float64) *trialFrame {
	lambda := float32(math.Exp2(price))
	out := &trialFrame{price: price, count: f.tables.count}
	f.helper.split(out.count, func(start, end int) {
		var scratch [maxBands]priceRow
		for i := start; i < end; i++ {
			f.tables.units[i].trial(lambda, &scratch, &out.units[i])
		}
	})
	for i := range out.count {
		out.distortion += out.units[i].distortion
	}
	return out
}

// realize quantizes the lines and tightens the scalefactor parameters.
func (t *trialUnit) realize(u *unitTable, out *quantizedUnit) {
	short := u.block == blockShort
	count, split := scaleLayout(short)
	out.block = u.block
	out.globalGain = uint8(t.choice.gain)
	out.scale = t.choice.scale != 0
	out.preflag = t.choice.pre
	out.subblockGain = t.choice.sub
	out.scalefactors = t.scalefactors
	out.scalefactorCount = count
	out.distortion = t.distortion
	out.lines = [576]int16{}
	bands := u.bands()
	for i := range bands {
		if s := t.selections[i]; s.k != 0 {
			bands[i].write(s, out.lines[bands[i].start:bands[i].end()])
		}
	}
	if !short && !out.preflag {
		fits := true
		for b := 11; b < 21; b++ {
			fits = fits && int(out.scalefactors[b]) >= preemphasis[b]
		}
		if fits {
			out.preflag = true
			for b := 11; b < 21; b++ {
				out.scalefactors[b] -= uint8(preemphasis[b])
			}
		}
	}
	var first, second uint8
	for _, v := range out.scalefactors[:split] {
		first = max(first, v)
	}
	for _, v := range out.scalefactors[split:count] {
		second = max(second, v)
	}
	best := -1
	for i, w := range scaleWidths {
		if int(first) < 1<<w[0] && int(second) < 1<<w[1] &&
			(best < 0 || scaleBits(short, i) < scaleBits(short, best)) {
			best = i
		}
	}
	out.compress = uint8(best)
}
