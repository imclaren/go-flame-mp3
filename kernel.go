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

// smallParams holds the inverse step, the smallest scaled values that give
// magnitudes of one and two, and the two reconstructed levels.
type smallParams struct{ inv, one, two, step, level2 float32 }

func (t *bandTable) scoreSmall(step, inv float32, limits *[2]float32, peak int, trim, needEnergy bool, codes *smallCodes) bandScore {
	p := smallParams{inv, limits[0], limits[1], step, float32(pow43[2] * step)}
	if peak < 2 {
		p.two = float32(math.Inf(1))
	}
	var sums [2][4]float32
	scoreGroups(t.powers, t.magnitudes, &p, codes, &sums)
	groups := len(t.powers) / 4
	var extra float32
	tail := -1
	if n := 4 * groups; n+2 == len(t.powers) {
		powers, mag := t.powers[n:], t.magnitudes[n:]
		levels := [4]float32{0, step, p.level2, 0}
		v0, v1 := float32(powers[0]*inv), float32(powers[1]*inv)
		c0 := above(v0, p.one) + above(v0, p.two)
		c1 := above(v1, p.one) + above(v1, p.two)
		d := mag[0] - levels[c0&3]
		extra = fma32(d, d, 0)
		d = mag[1] - levels[c1&3]
		extra = fma32(d, d, extra)
		tail = int(c0<<6 | c1<<4)
		codes[groups] = uint8(tail)
	}
	out := bandScore{noise: sumLanes(&sums) + extra}
	out.bits, out.energy = smallCost(codes, groups, tail, peak, trim, step, p.level2, needEnergy)
	return out
}

// scoreGroupsGo quantizes all complete groups of four lines to magnitudes of
// at most two. It stores the codes and sums the squared errors in lanes.
func scoreGroupsGo(powers, mag []float32, p *smallParams, codes *smallCodes, sums *[2][4]float32) {
	levels := [4]float32{0, p.step, p.level2, 0}
	for group := 0; len(powers) >= 4 && len(mag) >= 4 && group < len(codes); group++ {
		v0, v1 := float32(powers[0]*p.inv), float32(powers[1]*p.inv)
		v2, v3 := float32(powers[2]*p.inv), float32(powers[3]*p.inv)
		c0 := above(v0, p.one) + above(v0, p.two)
		c1 := above(v1, p.one) + above(v1, p.two)
		c2 := above(v2, p.one) + above(v2, p.two)
		c3 := above(v3, p.one) + above(v3, p.two)
		s := &sums[group&1]
		d := mag[0] - levels[c0&3]
		s[0] = fma32(d, d, s[0])
		d = mag[1] - levels[c1&3]
		s[1] = fma32(d, d, s[1])
		d = mag[2] - levels[c2&3]
		s[2] = fma32(d, d, s[2])
		d = mag[3] - levels[c3&3]
		s[3] = fma32(d, d, s[3])
		codes[group] = c0<<6 | c1<<4 | c2<<2 | c3
		powers, mag = powers[4:], mag[4:]
	}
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
				// A line of zero does not change the sum.
				for ; c != 0; c <<= 2 {
					y := levels[c>>6]
					energy = fma32(y, y, energy)
				}
			}
		}
		return uint16(min(sum&65535, sum>>16&65535, sum>>32&65535)), energy
	}
	// Only a trimmed band needs the last group that is not silent.
	var trimmed uint64
	var last uint8
	if trim && tail <= 0 {
		for _, c := range codes[:groups] {
			sum += binaryBook[c]
			if c != 0 {
				last, trimmed = c, sum
			}
		}
	} else {
		for _, c := range codes[:groups] {
			sum += binaryBook[c]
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

// largeSums holds the results of scoreLargeGroups.
type largeSums struct {
	noise  [2][4]float32
	cost   uint64
	energy float32
}

func (t *bandTable) scoreLarge(step, inv float32, peak int, needEnergy bool) bandScore {
	family := huffFamily(peak)
	book := &families[family]
	var sums largeSums
	scoreLargeGroups(t.powers, t.magnitudes, step, inv, book, &sums)
	cost, energy := sums.cost, sums.energy
	var extra float32
	if n := len(t.powers) &^ 3; n+2 == len(t.powers) {
		powers, mag := t.powers[n:], t.magnitudes[n:]
		v0, v1 := float32(powers[0]*inv), float32(powers[1]*inv)
		q0 := uint32(v0 + roundAdjust[uint32(v0)&8191])
		q1 := uint32(v1 + roundAdjust[uint32(v1)&8191])
		y0, y1 := float32(pow43[q0&8191]*step), float32(pow43[q1&8191]*step)
		cost += book[uint8(min(q0, 15)<<4|min(q1, 15))]
		d0, d1 := mag[0]-y0, mag[1]-y1
		extra = fma32(d1, d1, fma32(d0, d0, 0))
		energy = fma32(y1, y1, fma32(y0, y0, energy))
	}
	out := bandScore{noise: sumLanes(&sums.noise) + extra, bits: uint16(chooseTable(cost, family, escapeNeed(peak)).bits)}
	if needEnergy {
		out.energy = energy
	}
	return out
}

// scoreLargeGroupsGo quantizes all complete groups of four lines. It adds
// their squared errors in lanes, their sizes and their energy. The scaled
// values are at most maxScaled.
func scoreLargeGroupsGo(powers, mag []float32, step, inv float32, book *packedBook, out *largeSums) {
	cost, energy := out.cost, out.energy
	for group := 0; len(powers) >= 4 && len(mag) >= 4; group++ {
		v0, v1 := float32(powers[0]*inv), float32(powers[1]*inv)
		v2, v3 := float32(powers[2]*inv), float32(powers[3]*inv)
		q0 := uint32(v0 + roundAdjust[uint32(v0)&8191])
		q1 := uint32(v1 + roundAdjust[uint32(v1)&8191])
		q2 := uint32(v2 + roundAdjust[uint32(v2)&8191])
		q3 := uint32(v3 + roundAdjust[uint32(v3)&8191])
		y0, y1 := float32(pow43[q0&8191]*step), float32(pow43[q1&8191]*step)
		y2, y3 := float32(pow43[q2&8191]*step), float32(pow43[q3&8191]*step)
		cost += book[uint8(min(q0, 15)<<4|min(q1, 15))] + book[uint8(min(q2, 15)<<4|min(q3, 15))]
		s := &out.noise[group&1]
		d0, d1, d2, d3 := mag[0]-y0, mag[1]-y1, mag[2]-y2, mag[3]-y3
		s[0] = fma32(d0, d0, s[0])
		s[1] = fma32(d1, d1, s[1])
		s[2] = fma32(d2, d2, s[2])
		s[3] = fma32(d3, d3, s[3])
		energy = fma32(y3, y3, fma32(y2, y2, fma32(y1, y1, fma32(y0, y0, energy))))
		powers, mag = powers[4:], mag[4:]
	}
	out.cost, out.energy = cost, energy
}
