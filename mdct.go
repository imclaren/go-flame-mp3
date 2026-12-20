// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME newmdct.c (mdct_sub48, mdct_long, mdct_short) and lame.c.
// Copyright (c) 1999-2000 Takehiro Tominaga.

package flame

import "math"

// lowpassEdges returns the transition of the low-pass filter as fractions of
// the output bandwidth.
func (c Config) lowpassEdges() (from, to float32) {
	per := c.perChannel()
	cutoff, width := 20500, 0
	switch {
	case c.highProfile():
		cutoff, width = 19000, 1000
		if c.kbps == 64 {
			cutoff = 18500
		}
	case per <= 39:
		cutoff, width = 17500, 2000
	case per <= 47:
		cutoff, width = 18500, 2000
	case per <= 64:
		cutoff, width = 20000, 2000
	case c.channels == Stereo:
		switch c.kbps {
		case 160:
			cutoff = 17500
		case 192:
			cutoff = 18600
		case 224:
			cutoff = 19400
		case 256:
			cutoff = 19700
		}
	}
	nyquist := float32(float32(c.sampleRate) * 0.5)
	lo := float32(cutoff-width) / nyquist
	hi := float32(cutoff) / nyquist
	// Snap the transition to bands and begin three quarters of a band early.
	stop := 0
	for stop < 32 && float32(stop)/31 < hi {
		stop++
	}
	first := 0
	for first < stop && float32(first)/31 <= lo {
		first++
	}
	return (float32(first) - 0.75) / 31, float32(stop) / 31
}

func (c Config) lowpassHz() float32 {
	_, to := c.lowpassEdges()
	return float32(float32(to*0.5) * float32(c.sampleRate))
}

// mdct is the hybrid transform of one channel. It retains the previous
// granule for the overlap.
type mdct struct {
	previous subbands
	response [32]float32
	// active is the number of bands that the low-pass filter keeps.
	active int
}

func newMDCT(c Config) mdct {
	var m mdct
	from, to := c.lowpassEdges()
	for i := range m.response {
		ratio := (float32(float32(i)*(1.0/31.0)) - from) / (to - from)
		switch {
		case ratio <= 0:
			m.response[i] = 1
		case ratio >= 1:
			m.response[i] = 0
		default:
			m.response[i] = float32(math.Cos(float64(ratio) * (math.Pi / 2)))
		}
	}
	for m.active < 32 && m.response[m.active] != 0 {
		m.active++
	}
	return m
}

// transform writes 32 groups of 18 lines. For a short block, each group
// interleaves three windows. It scales current and keeps a copy.
func (m *mdct) transform(current *subbands, block blockType, lines *[576]float32) {
	*lines = [576]float32{}
	window := &longWindow
	switch block {
	case blockStart:
		window = &startWindow
	case blockStop:
		window = &stopWindow
	}
	var in [36]float32
	for band := range m.active {
		band &= 31
		gain := m.response[band]
		for t := range 18 {
			in[t] = m.previous[t][band]
			v := float32(current[t][band] * gain)
			current[t][band] = v
			in[18+t] = v
		}
		out := (*[18]float32)(lines[18*band:])
		if block == blockShort {
			mdctShort(&in, out)
		} else {
			mdctLong(&in, window, out)
		}
	}
	m.previous = *current
	if block == blockShort {
		return
	}
	// Reduce the aliasing at each band boundary, including the boundary
	// between the last active band and the first muted one.
	for n := 0; n < min(m.active, 31); n++ {
		p := (*[16]float32)(lines[18*n+10:])
		for k := range 8 {
			low, high := p[7-k], p[8+k]
			p[7-k] = fma32(low, aliasCS[k], float32(high*aliasCA[k]))
			p[8+k] = fma32(-low, aliasCA[k], float32(high*aliasCS[k]))
		}
	}
}

// mdctShort computes three overlapping 12-point transforms, which start at
// offsets 6, 12 and 18.
func mdctShort(x *[36]float32, out *[18]float32) {
	const (
		trig      = 1.907525191737281e-11
		mid       = 2.069978111953089e-11
		root3Half = 0.8660254037844387
	)
	for window := range 3 {
		start := 6 * (window + 1)
		var a [6]float32
		for i, w := range shortWindow {
			a[i] = fma32(x[start+i], w, -x[start+5-i])
			a[i+3] = fma32(x[start+11-i], w, x[start+6+i])
		}
		c0 := fma32(a[2], shortWindow[0], -a[5])
		c1 := fma32(a[0], shortWindow[2], -a[3])
		s0 := fma32(a[5], shortWindow[0], a[2])
		s1 := fma32(a[3], shortWindow[2], a[0])
		// The reference stores these two terms as float32.
		c := float64(float32(float64(fma32(a[1], shortWindow[1], -a[4])) * mid))
		s := float64(float32(float64(fma32(a[4], shortWindow[1], a[1])) * mid))
		cp := float64(float64(c0+c1) * trig)
		sp := float64(float64(s0+s1) * trig)
		cm := float32(float64(float64(c0-c1)*root3Half) * trig)
		sm := float32(float64(float64(s1-s0)*root3Half) * trig)
		odd := float32(float64(sp*0.5) + s)
		even := float32(float64(cp*0.5) - c)
		out[window] = float32(cp + c)
		out[3+window] = cm - odd
		out[6+window] = cm + odd
		out[9+window] = even + sm
		out[12+window] = even - sm
		out[15+window] = float32(s - sp)
	}
}

// mdctLong folds the window and applies the factored 18-point transform. The
// two nine-point halves give pairs of lines with opposite sine terms.
func mdctLong(x, w *[36]float32, out *[18]float32) {
	var v [18]float32
	for i := range 9 {
		a := fma32(x[35-i], w[27+i], float32(x[i+18]*w[i+18]))
		b := fma32(-x[17-i], w[9+i], float32(x[i]*w[i]))
		v[i] = fma32(-b, mdctTan[i], a)
		v[i+9] = fma32(a, mdctTan[i], b)
	}
	c0, c1, c2, c3 := mdctCos[0], mdctCos[1], mdctCos[2], mdctCos[3]
	c4, c5, c6, c7 := mdctCos[4], mdctCos[5], mdctCos[6], mdctCos[7]

	a := v[17] - v[9]
	b := float32((v[16] - v[10]) * c6)
	c := v[15] - v[11]
	d := v[14] - v[12]
	e := v[0] + v[8]
	f := v[1] + v[7]
	g := v[2] + v[6]
	h := v[3] + v[5]
	sum := e + g - h
	diff := f - v[4]
	p, q := float32((a-c-d)*c6), fma32(sum, c7, diff)
	out[5], out[6] = p+q, p-q
	f = fma32(f, c7, v[4])
	p = fma32(d, c2, fma32(c, c1, fma32(a, c0, b)))
	q = fma32(h, c3, fma32(-g, c5, fma32(-e, c4, f)))
	out[1], out[2] = p+q, p-q
	p = fma32(d, c0, fma32(-c, c2, float32(a*c1)-b))
	q = fma32(h, c4, fma32(-g, c3, fma32(-e, c5, f)))
	out[9], out[10] = p+q, p-q
	p = fma32(-d, c1, fma32(c, c0, float32(a*c2)-b))
	q = fma32(-h, c5, fma32(g, c4, float32(e*c3)-f))
	out[13], out[14] = p+q, p-q

	a = v[8] - v[0]
	b = float32((v[7] - v[1]) * c6)
	c = v[6] - v[2]
	d = v[5] - v[3]
	e = v[17] + v[9]
	f = v[16] + v[10]
	g = v[15] + v[11]
	h = v[14] + v[12]
	even := e + g + h
	mid := f + v[13]
	p, q = float32(even*c7)-mid, float32((a-c+d)*c6)
	out[11], out[12] = p+q, p-q
	f = fma32(-f, c7, v[13])
	p = fma32(h, c5, fma32(g, c4, float32(e*c3)-f))
	q = fma32(d, c1, fma32(c, c0, fma32(a, c2, b)))
	out[3], out[4] = p+q, p-q
	p = fma32(-h, c4, fma32(-g, c3, fma32(-e, c5, f)))
	q = fma32(-d, c0, fma32(-c, c2, fma32(a, c1, b)))
	out[7], out[8] = p+q, p-q
	p = fma32(-h, c3, fma32(-g, c5, fma32(-e, c4, f)))
	q = fma32(-d, c2, fma32(c, c1, float32(a*c0)-b))
	out[15], out[16] = p+q, p-q
	out[0] = even + mid
	out[17] = sum - diff
}
