// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME psymodel.c (vbrpsy_attack_detection, short_preecho).

package flame

// detector finds transients in one of the left, right, mid or side signals.
type detector struct {
	peaks [9]float32
	last  int
}

// attack describes the transients of one granule.
type attack struct {
	short    bool
	position [4]int
	previous int
	factor   [3]float32
}

// highpass is the 21-tap filter that precedes the peak detection.
func highpass(pcm *[1024]float32, out *[576]float32) {
	x := pcm[397:]
	for i := range out {
		w := (*[21]float32)(x[i:])
		y := w[10]
		y = fma32(2*-0.00851586, w[1]+w[20], y)
		y = fma32(2*0.0209036, w[3]+w[18], y)
		y = fma32(2*-0.0438162, w[5]+w[16], y)
		y = fma32(2*0.0931738, w[7]+w[14], y)
		y = fma32(2*-0.313819, w[9]+w[12], y)
		out[i] = y
	}
}

// detectAttacks returns one result for mono input, or four for stereo input
// in left, right, mid, side order.
func detectAttacks(detectors []detector, pcm [][1024]float32, threshold, side float32) [4]attack {
	var left, right [576]float32
	var levels [4][9]float32
	var out [4]attack
	highpass(&pcm[0], &left)
	if len(pcm) == 1 {
		for i := range levels[0] {
			p := float32(1)
			for _, x := range left[64*i : 64*i+64] {
				p = max(p, abs32(x))
			}
			levels[0][i] = p
		}
		out[0] = detectors[0].detect(&levels[0], threshold)
		return out
	}
	highpass(&pcm[1], &right)
	for i := range levels[0] {
		l := left[64*i : 64*i+64]
		r := right[64*i : 64*i+64]
		a, b, c, d := float32(1), float32(1), float32(1), float32(1)
		for j, x := range l {
			y := r[j]
			a = max(a, abs32(x))
			b = max(b, abs32(y))
			c = max(c, abs32(x+y))
			d = max(d, abs32(x-y))
		}
		levels[0][i], levels[1][i], levels[2][i], levels[3][i] = a, b, c, d
	}
	for i := range out {
		t := threshold
		if i == 3 {
			t = side
		}
		out[i] = detectors[i].detect(&levels[i], t)
	}
	return out
}

func (d *detector) detect(current *[9]float32, threshold float32) attack {
	var peaks [12]float32
	copy(peaks[:3], d.peaks[6:])
	var a attack
	var sums [4]float32
	for i := range peaks {
		var ratio float32
		if i < 3 {
			ratio = peaks[i] / d.peaks[4+i]
		} else {
			p := current[i-3]
			peaks[i] = p
			old := peaks[i-2]
			if p > old {
				ratio = p / old
			} else if old > float32(10*p) {
				ratio = old / float32(10*p)
			}
		}
		sums[i/3] += peaks[i]
		if ratio > threshold && a.position[i/3] == 0 {
			a.position[i/3] = i%3 + 1
		}
	}
	copy(d.peaks[:], peaks[3:])
	for i := range a.factor {
		switch {
		case float32(peaks[5+i*3]*6) >= sums[i+1]:
			a.factor[i] = 1
		case float32(peaks[4+i*3]*6) < sums[i+1]:
			a.factor[i] = 0.25
		default:
			a.factor[i] = 0.5
		}
	}
	// Reject repeated peaks of similar size in periodic signals.
	for i := 1; i < 4; i++ {
		x, y := sums[i-1], sums[i]
		if max(x, y) < 40000 && x < float32(1.7*y) && y < float32(1.7*x) {
			if i == 1 && a.position[0] <= a.position[i] {
				a.position[0] = 0
			}
			a.position[i] = 0
		}
	}
	a.previous = d.last
	if a.position[0] <= a.previous {
		a.position[0] = 0
	}
	a.short = a.previous == 3 || a.position != [4]int{}
	for i := 1; i < 4; i++ {
		if a.position[i-1] != 0 {
			a.position[i] = 0
		}
	}
	d.last = a.position[2]
	return a
}

// limitPreecho lowers the short thresholds that precede a transient.
func (a *attack) limitPreecho(current, previous *[maxBands]mask) {
	limit := func(x, y, r float32) float32 {
		if y > 0 && x < y {
			return float32(pow32(x/y, r) * y)
		}
		return y
	}
	for b := 0; b < maxBands; b += 3 {
		last, earlier := previous[b+2].threshold, previous[b+1].threshold
		for i := range 3 {
			m := &current[b+i]
			t := float32(m.threshold * 0.8)
			if a.position[i] >= 2 || a.position[i+1] == 1 {
				t = limit(last, t, 0.36)
			}
			before := a.previous
			if i > 0 {
				before = a.position[i-1]
			}
			if a.position[i] == 1 {
				t = limit(last, t, 0.18)
			} else if before == 3 {
				t = limit(earlier, t, 0.18)
			}
			m.threshold = float32(t * a.factor[i])
			earlier, last = last, m.threshold
		}
	}
}

// blockTransition returns the final window of the previous granule and the
// provisional window of the next one. The delay of one granule lets a
// pending stop window become another short block.
func blockTransition(old blockType, short bool) (block, next blockType) {
	switch {
	case old == blockLong && short:
		return blockStart, blockShort
	case short:
		return blockShort, blockShort
	case old == blockShort:
		return blockShort, blockStop
	default:
		return old, blockLong
	}
}
