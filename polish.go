// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from the final optimization of FLAME fq_frame_solve.

package flame

// polisher edits the chosen frame. It scores each edit with the exact size
// and with the value of the bits that remain for later frames.
type polisher struct {
	frame     *quantFrame
	out       *quantizedFrame
	available int
	future    []float32
	profile   quantProfile
	lp        float32
	edges     []int
}

// unitBudget prices the size of one unit while the others stay fixed.
type unitBudget struct {
	future      []float32
	available   int
	other       int
	part2       int
	stereoLimit int
}

func (b *unitBudget) cost(bits int) float32 {
	return b.future[min((b.available-b.other-bits)/8, len(b.future)-1)]
}

// limit returns the largest Huffman size that could still win, or false.
func (b *unitBudget) limit(current, delta float32) (int, bool) {
	target := current - delta - 1e-6
	left := partitionPoint(len(b.future), func(i int) bool { return b.future[i] >= target })
	if left == len(b.future) || b.other+b.part2+8*left > b.available {
		return 0, false
	}
	// The stereo limit applies to exact sizes only, and not to estimates.
	return min(b.available-b.other-8*left, maxUnitBits) - b.part2, true
}

func (p *polisher) budget(i, comp int) unitBudget {
	b := unitBudget{
		future:      p.future,
		available:   p.available,
		other:       p.out.bits - p.out.units[i].bits,
		part2:       scaleBits(false, comp),
		stereoLimit: maxUnitBits,
	}
	if p.frame.config.channels == Stereo {
		b.stereoLimit = maxGranuleBits - p.out.units[i^1].bits
	}
	return b
}

func (p *polisher) accept(i, bits int, distortion float32, layout huffLayout) {
	u := &p.out.units[i]
	p.out.bits += bits - u.bits
	p.out.distortion = max(p.out.distortion+distortion, 0)
	u.bits = bits
	u.distortion = max(u.distortion+distortion, 0)
	p.out.layouts[i] = layout
}

// attempt accepts new lines when they lower the cost. A limit of zero or
// more also caps the scalefactors of the listed bands for a new index.
func (p *polisher) attempt(i int, lines *[576]int16, comp, limit int, bands []int) {
	u := &p.out.units[i]
	var dd, dp float32
	for _, b := range bands {
		t := &p.frame.tables.units[i].storage[b]
		s := u.exponent(b)
		old := p.profile.measure(t, u.lines[t.start:t.end()], stepSize(s))
		if limit >= 0 {
			s += u.gap() * (int(u.scalefactors[b]) - limit)
		}
		next := p.profile.measure(t, lines[t.start:t.end()], stepSize(s))
		dd += next.distortion - old.distortion
		dp += next.penalty - old.penalty
	}
	delta := dd + float32(p.lp*dp)
	budget := p.budget(i, comp)
	current := budget.cost(u.bits)
	most, ok := budget.limit(current, delta)
	if !ok {
		return
	}
	var q [576]uint16
	magnitudes(lines, &q)
	layout := findLayout(&q, blockLong, p.edges)
	bits := budget.part2 + layout.bits
	if layout.bits > most || bits > budget.stereoLimit || !(delta+(budget.cost(bits)-current) < -1e-6) {
		return
	}
	p.accept(i, bits, dd, layout)
	u.lines = *lines
	u.compress = uint8(comp)
	if limit >= 0 {
		for _, b := range bands {
			u.scalefactors[b] = uint8(limit)
		}
	}
}

// pull moves the end of the pairs down by reducing the last small values.
func (p *polisher) pull(i int) {
	u := &p.out.units[i]
	bands := p.frame.tables.units[i].bands()
	big := p.out.layouts[i].ends[2]
	if big == 0 {
		return
	}
	last := 0
	for p.edges[last+1] < big {
		last++
	}
	for start := last; start >= max(last-5, 0) && p.edges[start] < big; start-- {
		next := u.lines
		var affected [22]int
		count, used := 0, 0
		for b := start; b < len(bands) && bands[b].start < big; b++ {
			changed := false
			lines := next[bands[b].start:min(bands[b].end(), big)]
			for j, v := range lines {
				if v > 3 || v < -3 {
					return
				}
				if v > 1 {
					lines[j] = 1
				} else if v < -1 {
					lines[j] = -1
				} else {
					continue
				}
				changed = true
				count++
			}
			if changed {
				affected[used] = b
				used++
			}
		}
		if count < 1 || count > 10 {
			return
		}
		p.attempt(i, &next, int(u.compress), -1, affected[:used])
		big = p.out.layouts[i].ends[2]
	}
}

func peakMagnitude(lines []int16) int {
	var m uint16
	for _, v := range lines {
		m = max(m, magnitude(v))
	}
	return int(m)
}

// scales tries both neighbours of each scalefactor.
func (p *polisher) scales(i int) {
	if p.profile.side && p.out.layouts[i].ends[2] < 32 {
		return
	}
	u := &p.out.units[i]
	budget := p.budget(i, int(u.compress))
	widths := scaleWidths[u.compress]
	current := budget.cost(u.bits)
	gap := u.gap()
	var q [576]uint16
	magnitudes(&u.lines, &q)
	var buffer [maxBandLines]int16
	for k := range 21 {
		t := &p.frame.tables.units[i].storage[k]
		width := widths[0]
		if k >= 11 {
			width = widths[1]
		}
		if width == 0 {
			continue
		}
		start, end := t.start, t.end()
		lines, trial := u.lines[start:end], buffer[:end-start]
		sf, original := int(u.scalefactors[k]), u.exponent(k)
		previous := original
		var old bandState
		measured, touched := false, false
		// The second trial also starts from the original scalefactor.
		for _, d := range [2]int{-1, 1} {
			s := original - d*gap
			if sf+d < 0 || sf+d >= 1<<width || !t.writeNormal(s, trial) || equalLines(trial, lines) {
				continue
			}
			if !measured {
				old, measured = p.profile.measure(t, lines, stepSize(previous)), true
			}
			next := p.profile.measure(t, trial, stepSize(s))
			dd := next.distortion - old.distortion
			delta := dd + float32(p.lp*(next.penalty-old.penalty))
			limit, ok := budget.limit(current, delta)
			if !ok {
				continue
			}
			if a, ok := t.normalBits(previous); ok {
				if b, ok := t.normalBits(s); ok && b+u.bits > limit+budget.part2+a+3 {
					continue
				}
			}
			touched = true
			for j, v := range trial {
				q[start+j] = magnitude(v)
			}
			layout := &p.out.layouts[i]
			family := huffFamily(peakMagnitude(trial))
			// Price a binary edit at the current split first.
			if start >= layout.ends[2] && family <= 1 {
				if bits, ok := layout.tailCost(&q, end); ok && (bits > limit || bits+budget.part2 > budget.stereoLimit ||
					delta+(budget.cost(bits+budget.part2)-current) >= -1e-6) {
					continue
				}
			}
			if end < layout.ends[2] || (end == layout.ends[2] && family > 1) {
				margin := 4
				if family == huffFamily(peakMagnitude(lines)) {
					margin = 1
				}
				if layout.fixedCost(&q, end) > limit+margin {
					continue
				}
			}
			found := findLayout(&q, blockLong, p.edges)
			bits := budget.part2 + found.bits
			if found.bits > limit || bits > budget.stereoLimit {
				continue
			}
			value := budget.cost(bits)
			if delta+(value-current) < -1e-6 {
				copy(lines, trial)
				u.scalefactors[k] = uint8(sf + d)
				p.accept(i, bits, dd, found)
				touched = false
				current, previous, old = value, s, next
			}
		}
		if touched {
			for j, v := range lines {
				q[start+j] = magnitude(v)
			}
		}
	}
}

func equalLines(a, b []int16) bool {
	for i, v := range a {
		if v != b[i] {
			return false
		}
	}
	return true
}

// shorten saves one bit per scalefactor when at most three of them need it.
func (p *polisher) shorten(i int) {
	u := &p.out.units[i]
groups:
	for group := range 2 {
		comp := int(u.compress)
		width := scaleWidths[comp][group]
		if width == 0 {
			continue
		}
		limit := 1<<(width-1) - 1
		this, other := u.scalefactors[:11], u.scalefactors[11:21]
		first := 0
		if group == 1 {
			this, other, first = other, this, 11
		}
		var peak uint8
		for _, v := range other {
			peak = max(peak, v)
		}
		next := -1
		for j, w := range scaleWidths {
			if w[group] == width-1 && int(peak) < 1<<w[1-group] &&
				(next < 0 || scaleBits(false, j) < scaleBits(false, next)) {
				next = j
			}
		}
		if next < 0 || scaleBits(false, next) >= scaleBits(false, comp) {
			continue
		}
		var over [3]int
		n := 0
		for k, v := range this {
			if int(v) > limit {
				if n == len(over) {
					continue groups
				}
				over[n] = first + k
				n++
			}
		}
		if n == 0 {
			continue
		}
		lines := u.lines
		for _, k := range over[:n] {
			t := &p.frame.tables.units[i].storage[k]
			s := u.exponent(k) + u.gap()*(int(u.scalefactors[k])-limit)
			if !t.writeNormal(s, lines[t.start:t.end()]) {
				continue groups
			}
		}
		p.attempt(i, &lines, next, limit, over[:n])
	}
}

func (f *quantFrame) polish(out *quantizedFrame, mode stereoMode, available int, future []float32) {
	p := polisher{
		frame: f, out: out, available: available, future: future,
		profile: newQuantProfile(f.config), edges: f.config.bandEdges(false),
	}
	p.lp = min(exp2f(out.price), p.profile.cap)
	n := int(f.config.channels)
	for _, pass := range [3]func(*polisher, int){(*polisher).pull, (*polisher).scales, (*polisher).shorten} {
		for ch := range n {
			p.profile.side = ch == 1 && mode == modeMidSide
			for _, i := range [2]int{ch, n + ch} {
				if u := &f.tables.units[i]; u.block == blockLong && u.count != 0 {
					pass(&p, i)
				}
			}
		}
	}
}
