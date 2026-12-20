// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME fq_rdoq_ex.

package flame

import "math/bits"

// bandState is the measured result of one quantized band.
type bandState struct{ noise, energy, distortion, penalty float32 }

func (p *quantProfile) state(t *bandTable, noise, energy float32) bandState {
	m := &t.metric
	return bandState{noise, energy, p.distortion(m, p.blended(m, noise, energy)), p.penalty(m, energy)}
}

func (p *quantProfile) change(old *bandState, t *bandTable, dn, de float32) bandState {
	return p.state(t, max(old.noise+dn, 0), max(old.energy+de, 0))
}

// measure reconstructs the lines of a band and measures the result.
func (p *quantProfile) measure(t *bandTable, lines []int16, step float32) bandState {
	var used int16
	for _, q := range lines {
		used |= q
	}
	if used == 0 {
		if t.envelope != 0 {
			return p.state(t, t.metric.energy, 0)
		}
		// The silent candidate already holds this distortion.
		s := bandState{noise: t.metric.energy, distortion: t.candidates.distortion[0]}
		if !p.side {
			s.penalty = t.metric.penalty
		}
		return s
	}
	var noise, energy float32
	for i, x := range t.magnitudes[:len(lines)] {
		y := float32(pow43[magnitude(lines[i])&8191] * step)
		e := x - y
		noise = fma32(e, e, noise)
		energy = fma32(y, y, energy)
	}
	return p.state(t, noise, energy)
}

func (s *bandState) delta(old *bandState, lp float32) float32 {
	return (s.distortion - old.distortion) + float32(lp*(s.penalty-old.penalty))
}

func magnitude(q int16) uint16 {
	if q < 0 {
		return uint16(-q)
	}
	return uint16(q)
}

func magnitudes(lines *[576]int16, out *[576]uint16) {
	for i, q := range lines {
		out[i] = magnitude(q)
	}
}

// exponent returns the step exponent of a band.
func (u *quantizedUnit) exponent(b int) int {
	sf := int(u.scalefactors[b])
	if u.preflag {
		sf += preemphasis[b]
	}
	return int(u.globalGain) - 8*int(u.subblockGain[b%3]) - u.gap()*sf
}

// gap is the change of the exponent for one unit of a scalefactor.
func (u *quantizedUnit) gap() int {
	if u.scale {
		return 4
	}
	return 2
}

// buildPairChanges computes the change in bits when one value of a pair
// moves down or up by one. The other value stays fixed, so its escape bits
// cancel. Row 16 holds zeros for magnitudes above 15, where the size does
// not change. A step between 14 and 15 includes the escape bits.
func buildPairChanges() {
	for id := 1; id < 32; id++ {
		book := &huffBooks[id]
		n, linbits := book.width, int8(book.linbits)
		for j, length := range book.lengths {
			x, y := j/n, j%n
			for lane := range 2 {
				old, other, stride := x, y, n
				if lane == 1 {
					old, other, stride = y, x, 1
				}
				d := &pairChanges[id][lane][16*old+other]
				if old > 0 {
					d[0] = int8(book.lengths[j-stride]) - int8(length)
					if old == 15 {
						d[0] -= linbits
					}
				}
				if old+1 < n {
					d[1] = int8(book.lengths[j+stride]) - int8(length)
					if old == 14 {
						d[1] += linbits
					}
				}
			}
		}
	}
}

// refiner changes single coefficients to reduce the cost of one unit.
type refiner struct {
	tables       []bandTable
	profile      *quantProfile
	selections   *[maxBands]selection
	lambda, lp   float32
	owner        [576]uint8
	step, invert [maxBands]float32
	states       [maxBands]bandState
	q            [576]uint16
}

func (r *refiner) distortion() float32 {
	var d float32
	for i := range r.tables {
		d += r.states[i].distortion
	}
	return d
}

func (r *refiner) cost(bits int) float32 {
	var penalty float32
	for i := range r.tables {
		penalty += r.states[i].penalty
	}
	return r.distortion() + float32(r.lambda*float32(bits)) + float32(r.lp*penalty)
}

// raiseLimit is the smallest scaled value that may rise from zero to one.
func (s *bandState) raiseLimit() float32 {
	if s.penalty > 0 {
		return 0.25
	}
	return 0.5945
}

// settled reports whether no line of the band can gain from a move upwards.
func (r *refiner) settled(b int) bool {
	return r.selections[b].rounding == roundNormal && r.states[b].penalty == 0 && r.tables[b].envelope == 0
}

// pairs tries to change each line of a region with a fixed book.
func (r *refiner) pairs(start, end, id int) {
	if id == 0 || start == end {
		return
	}
	book := &huffBooks[id]
	limit := uint16(book.width - 1)
	if book.linbits != 0 {
		limit = uint16(min(14+1<<book.linbits, 8191))
	}
	for b := int(r.owner[start]); b <= int(r.owner[end-1]); b++ {
		t := &r.tables[b]
		r.pairBand(b, max(t.start, start), min(t.end(), end), id, limit)
	}
}

func (r *refiner) pairBand(b, start, end, id int, limit uint16) {
	t, p := &r.tables[b], r.profile
	m := &t.metric
	changes := &pairChanges[id]
	step, inv := r.step[b], r.invert[b]
	normal := r.selections[b].rounding == roundNormal
	// With normal rounding and no envelope term, an edit can only win by
	// saving bits or by raising the energy to reduce a hole penalty.
	waveform := normal && t.envelope == 0
	mag := t.magnitudes[start-t.start : end-t.start]
	powers := t.powers[start-t.start:][:len(mag)]
	q := r.q[start:end][:len(mag)]
	s := r.states[b]
	raiseLimit := s.raiseLimit()
	var bound float32
	hasBound := false
	for i, x := range mag {
		old, other := q[i], min(q[i^1], 15)
		d := &changes[i&1][(min(old, 16)<<4|other)%272]
		down, up := d[0], d[1]
		bounded := waveform || (normal && hasBound && bound == 0)
		lower := old != 0 && (!bounded || down < 0)
		raise := old < limit && (!bounded || up < 0 || s.penalty != 0) &&
			(old != 0 || float32(powers[i]*inv) >= raiseLimit)
		if !lower && !raise {
			continue
		}
		y := float32(pow43[old&8191] * step)
		best, value, next := float32(-1e-7), old, s
		for k := range 2 {
			v, db := old-1, down
			if k == 0 {
				if !lower {
					continue
				}
			} else {
				if !raise {
					continue
				}
				v, db = old+1, up
			}
			z := float32(pow43[v&8191] * step)
			a, c := x-z, x-y
			dn := float32(a*a) - float32(c*c)
			de := float32(z*z) - float32(y*y)
			price := float32(r.lambda * float32(db))
			if waveform {
				if db >= 0 && de <= 0 {
					continue
				}
			} else if db >= 0 && (de <= 0 || s.penalty == 0) && (dn >= 0 || normal) {
				if t.envelope == 0 {
					continue
				}
				if !hasBound {
					bound, hasBound = p.distortion(m, s.noise)-s.distortion, true
				}
				if bound+price >= best {
					continue
				}
			}
			noise, energy := max(s.noise+dn, 0), max(s.energy+de, 0)
			distortion := p.distortion(m, noise)
			// The new penalty is not negative. Removing the old one must
			// beat the best edit before the logarithm is worth computing.
			if (distortion-s.distortion)-float32(r.lp*s.penalty)+price >= best {
				continue
			}
			n := bandState{noise, energy, distortion, p.penalty(m, energy)}
			if change := n.delta(&s, r.lp) + price; change < best {
				best, value, next = change, v, n
			}
		}
		if value != old {
			// This pass scores the waveform only, so the difference between
			// the two measures vanishes after the first edit.
			bound, hasBound = 0, true
			q[i], s = value, next
			raiseLimit = s.raiseLimit()
		}
	}
	r.states[b] = s
}

// flipResult holds the states after an edit of a group of four lines. A band
// boundary can only fall between its two pairs.
type flipResult struct {
	mask   int
	delta  float32
	bands  [2]int
	states [2]bandState
	count  int
}

func (r *refiner) flip(i, mask int, fill bool) (f flipResult) {
	f.mask = mask
	if r.owner[i] == r.owner[i+3] {
		r.segment(&f, i, 4, mask, fill)
		return f
	}
	r.segment(&f, i, 2, mask>>2, fill)
	r.segment(&f, i+2, 2, mask&3, fill)
	return f
}

func (r *refiner) segment(f *flipResult, i, n, mask int, fill bool) {
	if mask == 0 {
		return
	}
	b := int(r.owner[i])
	t := &r.tables[b]
	step := r.step[b]
	v := -step
	if fill {
		v = step
	}
	var dn, de float32
	for lane, x := range t.magnitudes[i-t.start:][:n] {
		if mask&(1<<(n-1-lane)) != 0 {
			dn += float32(v * (step - float32(2*x)))
			de += float32(v * step)
		}
	}
	old := &r.states[b]
	next := r.profile.change(old, t, dn, de)
	f.delta += next.delta(old, r.lp)
	f.bands[f.count&1], f.states[f.count&1] = b, next
	f.count++
}

func (r *refiner) apply(i int, f *flipResult) {
	for k := range f.count {
		r.states[f.bands[k]] = f.states[k]
	}
	for lane := range 4 {
		r.q[i+lane] ^= uint16(f.mask>>(3-lane)) & 1
	}
}

func (r *refiner) pattern(i int) int {
	q := (*[4]uint16)(r.q[i:])
	return int(q[0]<<3 | q[1]<<2 | q[2]<<1 | q[3])
}

// quad edits one group of four binary lines. The first pass drops lines, and
// the second adds lines to sparse high bands.
func (r *refiner) quad(i int, lengths []uint8, fill bool) {
	old := r.pattern(i)
	price := func(a, b int) float32 {
		return float32(r.lambda * (float32(lengths[b]) - float32(lengths[a])))
	}
	allowed := 0
	if fill {
		if old == 0 || old == 15 {
			return
		}
		for lane := range 4 {
			b := int(r.owner[i+lane])
			if old&(8>>lane) == 0 && b >= 15 && r.tables[b].envelope > 0.01 &&
				r.states[b].energy < float32(r.tables[b].metric.energy*0.98) {
				allowed |= 8 >> lane
			}
		}
	} else {
		if old == 0 && r.owner[i] == r.owner[i+3] && r.settled(int(r.owner[i])) {
			return
		}
		for lane := range 4 {
			mask, b, k := 8>>lane, int(r.owner[i+lane]), i+lane
			t, step, prev := &r.tables[b], r.step[b], &r.states[b]
			v := -step
			if old&mask == 0 {
				if float32(t.powers[k-t.start]*r.invert[b]) < prev.raiseLimit() || r.settled(b) {
					continue
				}
				v = step
			}
			next := r.profile.change(prev, t, float32(v*(step-float32(2*t.magnitudes[k-t.start]))), float32(v*step))
			if next.delta(prev, r.lp)+price(old, old^mask) < -1e-7 {
				*prev = next
				r.q[k] ^= 1
				old ^= mask
			}
		}
		if bits.OnesCount(uint(old)) < 2 {
			return
		}
		allowed = old
	}
	best := float32(-1e-7)
	var edit flipResult
	try := func(mask int) {
		f := r.flip(i, mask, fill)
		if cost := f.delta + price(old, old^mask); cost < best {
			best, edit = cost, f
		}
	}
	// The first mask wins a tie. Drops run from all lines to fewer, and
	// fills run in ascending order.
	if fill {
		for mask := allowed & -allowed; mask != 0; mask = (mask - allowed) & allowed {
			try(mask)
		}
	} else {
		for mask := allowed; mask != 0; mask = (mask - 1) & allowed {
			if mask&(mask-1) != 0 {
				try(mask)
			}
		}
	}
	if edit.mask != 0 {
		r.apply(i, &edit)
	}
}

// trim finds the best end of the groups of four and clears the rest.
func (r *refiner) trim(start, end int, lengths []uint8) int {
	if start == end {
		return end
	}
	backup := r.states
	var distortion, penalty float32
	count := 0
	best, cut := float32(-1e-7), end
	for i := end - 4; i >= start; i -= 4 {
		mask := r.pattern(i)
		count += int(lengths[mask])
		if mask != 0 {
			// The envelope term uses the square root of the energy, so the
			// fused subtraction matters near zero.
			var changed uint64
			for line := i; line < i+4; line++ {
				if r.q[line] == 0 {
					continue
				}
				b := int(r.owner[line])
				t, step, s := &r.tables[b], r.step[b], &r.states[b]
				x := t.magnitudes[line-t.start]
				e := x - step
				s.noise = max(fma32(-e, e, fma32(x, x, s.noise)), 0)
				s.energy = max(fma32(-step, step, s.energy), 0)
				changed |= 1 << b
			}
			for ; changed != 0; changed &= changed - 1 {
				b := bits.TrailingZeros64(changed)
				old := r.states[b]
				next := r.profile.state(&r.tables[b], old.noise, old.energy)
				distortion += next.distortion - old.distortion
				penalty += next.penalty - old.penalty
				r.states[b] = next
			}
		}
		if v := distortion + float32(r.lp*penalty) - float32(r.lambda*float32(count)); v < best {
			best, cut = v, i
		}
	}
	r.states = backup
	for i := cut; i < end; i += 4 {
		if mask := r.pattern(i); mask != 0 {
			f := r.flip(i, mask, false)
			r.apply(i, &f)
		}
	}
	return cut
}

// rescue fills silent high bands with sparse lines when that reduces the
// cost.
func (r *refiner) rescue(end int, edges []int, layout *huffLayout) {
	for b := 17; b < len(r.tables); b++ {
		t, s := &r.tables[b], r.states[b]
		q := r.q[t.start:t.end()]
		if t.envelope <= 0.20 || t.metric.energy <= 1e-18 || peakOf(q) != 0 ||
			s.distortion+float32(r.lp*s.penalty) <= float32(r.lambda*float32(2+max(t.start-end, 0)/4)) {
			continue
		}
		step, inv := r.step[b], r.invert[b]
		var peak float32
		for _, x := range t.powers {
			peak = max(peak, x)
		}
		peak = float32(peak * inv)
		if !(peak >= 0.26792127 && peak < 1.7) {
			continue
		}
		before := r.cost(layout.bits)
		for i, x := range t.powers {
			v := float32(x * inv)
			q[i] = uint16(v + roundAdjust[uint32(v)&8191])
		}
		if peakOf(q) > 1 {
			clear(q)
			continue
		}
		t.fillQuads(q, 0.26792127/inv, t.airEnergy/float32(step*step))
		var noise, energy float32
		for i, v := range q {
			y := float32(float32(v) * step)
			e := t.magnitudes[i] - y
			noise += float32(e * e)
			energy += float32(y * y)
		}
		r.states[b] = r.profile.state(t, noise, energy)
		next := findLayout(&r.q, blockLong, edges)
		if r.cost(next.bits) < before-1e-7 {
			*layout = next
			end = max(end, t.end())
		} else {
			clear(q)
			r.states[b] = s
		}
	}
}

// refine improves the coefficients of one unit at a fixed price. It keeps
// the original unless the exact cost improves.
func (r *refiner) refine(u *quantizedUnit, layout huffLayout, table *unitTable, selections *[maxBands]selection,
	p *quantProfile, lambda float32, edges []int) huffLayout {
	if layout.count1End == 0 {
		return layout
	}
	r.tables, r.profile, r.selections = table.bands(), p, selections
	r.lambda, r.lp = lambda, min(lambda, p.cap)
	magnitudes(&u.lines, &r.q)
	before := r.q
	for b := range r.tables {
		t := &r.tables[b]
		owner := r.owner[t.start:t.end()]
		for i := range owner {
			owner[i] = uint8(b)
		}
		e := u.exponent(b)
		r.step[b], r.invert[b] = stepSize(e), inverseStep(e)
		r.states[b] = p.measure(t, u.lines[t.start:t.end()], r.step[b])
	}
	original := r.cost(layout.bits)
	u.distortion = r.distortion()
	start := 0
	for i, end := range layout.ends {
		id := layout.tables[i]
		// In switched blocks LAME does not refine a region that it priced
		// with book 14. The tables here use book 16 in its place.
		if u.block == blockLong || id != 16 || peakOf(r.q[start:end]) > 15 {
			r.pairs(start, end, id)
		}
		start = end
	}
	lengths := huffBooks[32+layout.count1Table].lengths
	for _, fill := range [2]bool{false, true} {
		if fill && p.airTarget == 0 {
			continue
		}
		for i := start; i < layout.count1End; i += 4 {
			r.quad(i, lengths, fill)
		}
	}
	end := r.trim(start, layout.count1End, lengths)
	next := layout
	if r.q != before {
		next = findLayout(&r.q, u.block, edges)
	}
	if p.airTarget > 0 && !p.side && u.block == blockLong {
		r.rescue(end, edges, &next)
	}
	if !(r.cost(next.bits) < original) {
		return layout
	}
	for i, x := range table.lines {
		u.lines[i] = signedLine(x, r.q[i])
	}
	u.bits += next.bits - layout.bits
	u.distortion = r.distortion()
	return next
}

// realize turns a trial into an exact frame and refines its coefficients.
func (f *quantFrame) realize(t *trialFrame, mode stereoMode) *quantizedFrame {
	lambda := exp2f(t.price)
	edges := f.config.bandEdges(false)
	out := &quantizedFrame{price: t.price, count: t.count}
	f.helper.split(t.count, func(start, end int) {
		p := newQuantProfile(f.config)
		var r refiner
		var q [576]uint16
		for i := start; i < end; i++ {
			u := &out.units[i]
			t.units[i].realize(&f.tables.units[i], u)
			magnitudes(&u.lines, &q)
			layout := findLayout(&q, u.block, edges)
			u.bits = scaleBits(u.block == blockShort, int(u.compress)) + layout.bits
			out.layouts[i] = layout
			if u.block == blockShort && u.bits > maxUnitBits {
				out.layouts[i] = huffLayout{}
				continue
			}
			p.side = mode == modeMidSide && i%2 == 1
			out.layouts[i] = r.refine(u, layout, &f.tables.units[i], &t.units[i].selections, &p, lambda, edges)
		}
	})
	out.total()
	return out
}
