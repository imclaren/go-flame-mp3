// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME fq_quant_noise_fits_fast and fq_quant_band.

package flame

import "math"

// bandScore is the noise, the reconstructed energy and the size of one
// quantized version of a band.
type bandScore struct {
	noise, energy float32
	bits          uint16
}

// binaryEnergy returns the sum of count squares of step, with the rounding
// of one fused operation per square. The steps have four significands, and
// an exact power of two scales the stored sums.
func binaryEnergy(step float32, count int) float32 {
	b := math.Float32bits(step)
	exponent := int(b>>23) - 127
	if exponent < -63 {
		var sum float32
		for range count {
			sum = fma32(step, step, sum)
		}
		return sum
	}
	// The top three fraction bits of 2^(i/4) are 0, 1, 3 and 5.
	slot := ((b>>20)&7 + 1) / 2
	return float32(onesEnergy[slot&3][count] * math.Float32frombits(uint32(exponent*2+127)<<23))
}

// score quantizes the band and measures the result. When the largest value
// is at most two, it also tries the wide rounding. It reports whether the
// wide version differs.
func (t *bandTable) score(step, inv float32, peak, widePeak int, trim, needEnergy bool) (normal, wide bandScore, hasWide bool) {
	if peak > 2 {
		return t.scoreLarge(step, inv, peak, needEnergy), wide, false
	}
	var a smallCodes
	normal = t.scoreSmall(step, inv, &roundLimits[0], peak, trim && peak < 2, needEnergy, &a)
	if widePeak != 0 {
		var b smallCodes
		wide = t.scoreSmall(step, inv, &roundLimits[1], widePeak, false, needEnergy, &b)
		hasWide = a != b
	}
	return normal, wide, hasWide
}

// smallCodes holds four lines in each byte.
type smallCodes [maxBandLines / 4]uint8

func above(x, limit float32) uint8 {
	if x >= limit {
		return 1
	}
	return 0
}

func (t *bandTable) scoreSmall(step, inv float32, limits *[2]float32, peak int, trim, needEnergy bool, codes *smallCodes) bandScore {
	levels := [4]float32{0, step, float32(pow43[2] * step), 0}
	one, two := limits[0], limits[1]
	if peak < 2 {
		two = float32(math.Inf(1))
	}
	powers, mag := t.powers, t.magnitudes[:len(t.powers)]
	var sums [2][4]float32
	group := 0
	for ; len(powers) >= 4 && len(mag) >= 4; powers, mag = powers[4:], mag[4:] {
		v0, v1 := float32(powers[0]*inv), float32(powers[1]*inv)
		v2, v3 := float32(powers[2]*inv), float32(powers[3]*inv)
		c0 := above(v0, one) + above(v0, two)
		c1 := above(v1, one) + above(v1, two)
		c2 := above(v2, one) + above(v2, two)
		c3 := above(v3, one) + above(v3, two)
		s := &sums[group&1]
		d := mag[0] - levels[c0&3]
		s[0] = fma32(d, d, s[0])
		d = mag[1] - levels[c1&3]
		s[1] = fma32(d, d, s[1])
		d = mag[2] - levels[c2&3]
		s[2] = fma32(d, d, s[2])
		d = mag[3] - levels[c3&3]
		s[3] = fma32(d, d, s[3])
		if group < len(codes) {
			codes[group] = c0<<6 | c1<<4 | c2<<2 | c3
		}
		group++
	}
	var extra float32
	tail := -1
	if len(powers) == 2 && len(mag) == 2 {
		v0, v1 := float32(powers[0]*inv), float32(powers[1]*inv)
		c0 := above(v0, one) + above(v0, two)
		c1 := above(v1, one) + above(v1, two)
		d := mag[0] - levels[c0&3]
		extra = fma32(d, d, 0)
		d = mag[1] - levels[c1&3]
		extra = fma32(d, d, extra)
		tail = int(c0<<6 | c1<<4)
		codes[group] = uint8(tail)
	}
	out := bandScore{noise: sumLanes(&sums) + extra}
	out.bits, out.energy = smallCost(codes, group, tail, peak, trim, step, levels[2], needEnergy)
	return out
}

func sumLanes(s *[2][4]float32) float32 {
	return ((s[0][0] + s[1][0]) + (s[0][1] + s[1][1])) + ((s[0][2] + s[1][2]) + (s[0][3] + s[1][3]))
}

// smallCost counts the bits of a band with magnitudes of at most two. A tail
// of -1 means that the band ends on a whole group.
func smallCost(codes *smallCodes, groups, tail, peak int, trim bool, step, level2 float32, needEnergy bool) (uint16, float32) {
	if peak == 0 {
		return 0, 0
	}
	var sum uint64
	var energy float32
	if peak == 2 {
		for _, c := range codes[:groups] {
			sum += ternaryBook[c]
		}
		if tail >= 0 {
			sum += ternaryHalfBook[tail&255]
			groups++
		}
		if needEnergy {
			levels := [4]float32{0, step, level2, 0}
			for _, c := range codes[:groups] {
				for shift := 6; shift >= 0; shift -= 2 {
					y := levels[c>>shift&3]
					energy = fma32(y, y, energy)
				}
			}
		}
		return uint16(min(sum&65535, sum>>16&65535, sum>>32&65535)), energy
	}
	var trimmed uint64
	var last uint8
	for _, c := range codes[:groups] {
		sum += binaryBook[c]
		if c != 0 {
			last, trimmed = c, sum
		}
	}
	if needEnergy {
		count := int(sum >> 48)
		if tail >= 0 {
			count += int(binaryHalfBook[tail&255] >> 48)
		}
		energy = binaryEnergy(step, count)
	}
	if trim && tail <= 0 {
		sum = trimmed
		if tail == 0 {
			// Trimming removes four lines at a time. When the last group
			// ends in a pair of zeros, its first pair becomes the half.
			if last&15 == 0 {
				sum += binaryHalfBook[last] - binaryBook[last]
			} else {
				sum += binaryHalfBook[0]
			}
		}
	} else if tail >= 0 {
		sum += binaryHalfBook[tail&255]
	}
	return uint16(min(sum&65535, sum>>16&65535, sum>>32&65535)), energy
}

// scoreFilled measures a binary band after fillQuads.
func (t *bandTable) scoreFilled(q []uint16, step float32) bandScore {
	var sums [2][4]float32
	var codes smallCodes
	levels := [2]float32{0, step}
	group := 0
	for ; 4*group+4 <= len(q); group++ {
		v, x := q[4*group:][:4], t.magnitudes[4*group:][:4]
		s := &sums[group&1]
		for i := range 4 {
			d := x[i] - levels[v[i]&1]
			s[i] = fma32(d, d, s[i])
		}
		codes[group] = uint8(v[0]<<6 | v[1]<<4 | v[2]<<2 | v[3])
	}
	var extra float32
	tail := -1
	if n := 4 * group; n < len(q) {
		for i := n; i < n+2; i++ {
			d := t.magnitudes[i] - levels[q[i]&1]
			extra = fma32(d, d, extra)
		}
		tail = int(q[n]<<6 | q[n+1]<<4)
		codes[group] = uint8(tail)
	}
	out := bandScore{noise: sumLanes(&sums) + extra}
	out.bits, out.energy = smallCost(&codes, group, tail, 1, t.last, step, 0, true)
	return out
}

func (t *bandTable) scoreLarge(step, inv float32, peak int, needEnergy bool) bandScore {
	powers, mag := t.powers, t.magnitudes[:len(t.powers)]
	family := huffFamily(peak)
	book := &families[family]
	var sums [2][4]float32
	var cost uint64
	var energy float32
	group := 0
	for ; len(powers) >= 4 && len(mag) >= 4; powers, mag = powers[4:], mag[4:] {
		v0, v1 := float32(powers[0]*inv), float32(powers[1]*inv)
		v2, v3 := float32(powers[2]*inv), float32(powers[3]*inv)
		q0 := uint32(v0 + roundAdjust[uint32(v0)&8191])
		q1 := uint32(v1 + roundAdjust[uint32(v1)&8191])
		q2 := uint32(v2 + roundAdjust[uint32(v2)&8191])
		q3 := uint32(v3 + roundAdjust[uint32(v3)&8191])
		y0, y1 := float32(pow43[q0&8191]*step), float32(pow43[q1&8191]*step)
		y2, y3 := float32(pow43[q2&8191]*step), float32(pow43[q3&8191]*step)
		cost += book[uint8(min(q0, 15)<<4|min(q1, 15))] + book[uint8(min(q2, 15)<<4|min(q3, 15))]
		s := &sums[group&1]
		d0, d1, d2, d3 := mag[0]-y0, mag[1]-y1, mag[2]-y2, mag[3]-y3
		s[0] = fma32(d0, d0, s[0])
		s[1] = fma32(d1, d1, s[1])
		s[2] = fma32(d2, d2, s[2])
		s[3] = fma32(d3, d3, s[3])
		if needEnergy {
			energy = fma32(y3, y3, fma32(y2, y2, fma32(y1, y1, fma32(y0, y0, energy))))
		}
		group++
	}
	var extra float32
	if len(powers) == 2 && len(mag) == 2 {
		v0, v1 := float32(powers[0]*inv), float32(powers[1]*inv)
		q0 := uint32(v0 + roundAdjust[uint32(v0)&8191])
		q1 := uint32(v1 + roundAdjust[uint32(v1)&8191])
		y0, y1 := float32(pow43[q0&8191]*step), float32(pow43[q1&8191]*step)
		cost += book[uint8(min(q0, 15)<<4|min(q1, 15))]
		d0, d1 := mag[0]-y0, mag[1]-y1
		extra = fma32(d1, d1, fma32(d0, d0, 0))
		energy = fma32(y1, y1, fma32(y0, y0, energy))
	}
	return bandScore{
		noise:  sumLanes(&sums) + extra,
		energy: energy,
		bits:   uint16(chooseTable(cost, family, escapeNeed(peak)).bits),
	}
}
