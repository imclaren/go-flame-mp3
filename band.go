// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME fq_build, fq_quant_band and fq_quant_air_c1.

package flame

import (
	"errors"
	"math"
	"sync"
)

var errSpectrum = errors.New("flame: the spectrum or the masking data is out of range")

// quantProfile holds the distortion settings of a bitrate.
type quantProfile struct {
	side        bool
	low, high   float32
	holeScale   float32
	floor       float32
	holePower   bool
	cap         float32
	fine        float32
	airTarget   float32
	highProfile bool
}

func newQuantProfile(c Config) quantProfile {
	per := c.perChannel()
	p := quantProfile{cap: 0.005, fine: 0.001, highProfile: c.highProfile()}
	var holeDB float32
	switch {
	case per <= 24:
		p.low, p.high, holeDB = 0.93, 1.29, 3.5
	case per <= 32:
		p.low, p.high, holeDB, p.holePower = 0.9138, 1.36, 5.776, true
	case per <= 40:
		p.low, p.high, holeDB, p.holePower = 0.9193, 1.2874, 5.776, true
	case per <= 48:
		p.low, p.high, holeDB, p.holePower = 0.9187, 1.3011, 5.866, true
	case per <= 64:
		p.low, p.high, holeDB, p.holePower = 0.98, 1.28, 6, true
	default:
		p.low, p.high, holeDB = 1.265, 0, 3.5
	}
	scale := float32(log10of2)
	p.holeScale = float32(-scale*10) / holeDB
	p.floor = pow32(10, float32(-0.1*holeDB))
	if per <= 64 {
		p.cap = 0.006
	}
	if per <= 48 {
		p.fine = 0.01
		p.airTarget = 0.94
	}
	if per <= 32 {
		p.airTarget = 0.95
	}
	return p
}

// bandMetric holds the terms of the distortion measure for one band.
type bandMetric struct {
	energy, amplitude, invMask, weight, blend, floor, penalty float32
}

func (p *quantProfile) exponent(x float32) float32 {
	if p.high > 0 && x > 1 {
		return p.high
	}
	return p.low
}

func (p *quantProfile) distortion(m *bandMetric, noise float32) float32 {
	x := float32(noise * m.invMask)
	return float32(m.weight * fastPow(x, p.exponent(x)))
}

// penalty grows as a band loses its energy.
func (p *quantProfile) penalty(m *bandMetric, energy float32) float32 {
	if p.side || m.penalty == 0 || energy >= m.energy {
		return 0
	}
	if energy <= m.floor {
		return m.penalty
	}
	lost := clamp32(float32(p.holeScale*fastLog2(energy/m.energy)), 0, 1)
	if p.holePower {
		lost = float32(lost * sqrt32(lost))
	}
	return float32(m.penalty * lost)
}

// blended mixes the waveform error with the error of the band's amplitude.
func (p *quantProfile) blended(m *bandMetric, noise, energy float32) float32 {
	if m.blend == 0 {
		return noise
	}
	deficit := m.amplitude - sqrt32(energy)
	env := float32(deficit * deficit)
	if energy > m.energy {
		env = float32(env * 2.5)
	}
	if p.highProfile && deficit > 0 {
		env += float32(0.72 * (float32(deficit*m.amplitude) - env))
	}
	return float32((1-m.blend)*noise) + float32(m.blend*env)
}

const (
	maxSteps = 64
	// prefixSteps limits the steps that a worker computes when it cannot
	// estimate the price.
	prefixSteps = 21
	// maxBandLines is the width of the widest band, the last at 48 kHz.
	maxBandLines = 192
	minExponent  = -130
	maxExponent  = 298
	maxScaled    = 8190
)

// These tables need thousands of powers, so the first encoder computes them
// instead of the package initialization.
var (
	initTables sync.Once
	// pow43 holds i^(4/3).
	pow43 [8192]float32
	// roundAdjust makes rounding halve the distance between magnitudes.
	roundAdjust [8192]float32
	// stepSizes and inverseSteps are indexed by the exponent.
	stepSizes, inverseSteps [maxExponent - minExponent + 1]float32
	// pairPowers holds the magnitudes of a pair that needs no escape.
	roundLimits [2][2]float32
	onesEnergy  [4][maxBandLines + 1]float32
	pairChanges [32][2][272][2]int8
)

func buildTables() {
	for i := range pow43 {
		pow43[i] = float32(math.Pow(float64(i), 4.0/3.0))
	}
	for i := range 8191 {
		mid := 0.5 * float64(pow43[i]+pow43[i+1])
		roundAdjust[i] = float32(float64(i) + 1 - math.Pow(mid, 0.75))
	}
	for i := range stepSizes {
		v := float64(minExponent + i - 210)
		stepSizes[i] = float32(math.Exp2(v * 0.25))
		inverseSteps[i] = float32(math.Exp2(-v * 0.1875))
	}
	// Find the first value that rounds up. A subtraction of the correction
	// could miss it by one unit in the last place.
	for r, rho := range [2]float32{1, 0.75} {
		for i := range roundLimits[r] {
			next := float32(i + 1)
			v := next - float32(rho*roundAdjust[i])
			for fma32(rho, roundAdjust[i], v) < next {
				v = math.Nextafter32(v, 1e9)
			}
			for {
				down := math.Nextafter32(v, -1e9)
				if fma32(rho, roundAdjust[i], down) < next {
					break
				}
				v = down
			}
			roundLimits[r][i] = v
		}
	}
	for i := range onesEnergy {
		v := stepSizes[210+i-minExponent]
		for n := 1; n <= maxBandLines; n++ {
			onesEnergy[i][n] = fma32(v, v, onesEnergy[i][n-1])
		}
	}
	buildPairChanges()
}

func stepSize(s int) float32    { return stepSizes[s-minExponent] }
func inverseStep(s int) float32 { return inverseSteps[s-minExponent] }

type rounding uint8

const (
	roundNormal rounding = iota
	roundWide
	roundFill
)

// selection names a quantized version of a band. It stays valid when the
// table grows. Step zero is silence.
type selection struct {
	k        uint8
	rounding rounding
}

// candidates holds the quantized versions of a band. Each property has its
// own slice, so that vector code can load it. The bits are integers.
type candidates struct {
	distortion, penalty, bits []float32
	selections                []selection
}

func (c *candidates) len() int { return len(c.distortion) }

func (c *candidates) add(distortion, penalty float32, bits uint16, s selection) {
	c.distortion = append(c.distortion, distortion)
	c.penalty = append(c.penalty, penalty)
	c.bits = append(c.bits, float32(bits))
	c.selections = append(c.selections, s)
}

func (c *candidates) truncate(n int) { *c = c.slice(0, n) }

func (c *candidates) slice(start, end int) candidates {
	return candidates{c.distortion[start:end], c.penalty[start:end], c.bits[start:end], c.selections[start:end]}
}

// bandTable holds the candidates of one band for a range of steps.
type bandTable struct {
	bandInput
	metric bandMetric
	// magnitudes and powers hold |x| and |x|^(3/4).
	lines, magnitudes, powers []float32
	start, band               int
	short, last               bool
	seed                      uint32
	zero                      int
	airEnergy                 float32
	// candidates are in step order, with up to three for each step.
	candidates candidates
	ends       [maxSteps]uint8
	peak       float32
	canExtend  bool
	active     int
	cap        float32
}

// bandSum keeps the reduction order of the reference. A difference in the
// last place can switch the whole hole penalty at the mask.
func bandSum(x []float32) float32 {
	var acc [16]float32
	for ; len(x) >= 16; x = x[16:] {
		b := (*[16]float32)(x)
		for i, v := range b {
			acc[i] = fma32(v, v, acc[i])
		}
	}
	var v [4]float32
	for i := range v {
		v[i] = (acc[i] + acc[i+4]) + (acc[i+8] + acc[i+12])
	}
	a, b, c, d := (v[0]+v[1])+(v[2]+v[3]), float32(0), float32(0), float32(0)
	for ; len(x) >= 4; x = x[4:] {
		a = fma32(x[0], x[0], a)
		b = fma32(x[1], x[1], b)
		c = fma32(x[2], x[2], c)
		d = fma32(x[3], x[3], d)
	}
	sum := (a + b) + (c + d)
	for _, v := range x {
		sum = fma32(v, v, sum)
	}
	return sum
}

// prepare fills the table for silence. The caller sets the position first.
func (t *bandTable) prepare(in *bandInput, p *quantProfile) error {
	t.bandInput = *in
	if !(in.mask >= 1e-30 && in.mask <= 1e20) || !(in.weight >= 0 && in.weight <= 1e12) ||
		!(in.holeCost >= 0 && in.holeCost <= 1e6) || !(in.envelope >= 0 && in.envelope <= 1) {
		return errSpectrum
	}
	var peak float32
	mag, powers := t.magnitudes[:len(t.lines)], t.powers[:len(t.lines)]
	for i, x := range t.lines {
		a := abs32(x)
		if !(a <= 1e10) {
			return errSpectrum
		}
		mag[i] = a
		powers[i] = sqrt32(float32(a * sqrt32(a)))
		peak = max(peak, a)
	}
	energy := bandSum(t.lines)
	t.metric = bandMetric{
		energy:    energy,
		amplitude: sqrt32(energy),
		invMask:   1 / in.mask,
		weight:    in.weight,
		blend:     in.envelope,
		floor:     float32(energy * p.floor),
	}
	if energy > in.mask {
		t.metric.penalty = in.holeCost
	}
	t.peak = sqrt32(float32(peak * sqrt32(peak)))
	silence := p.distortion(&t.metric, energy)
	if !(silence <= math.MaxFloat32) {
		return errSpectrum
	}
	t.candidates.truncate(0)
	t.candidates.add(silence, t.metric.penalty, 0, selection{})
	t.airEnergy = float32(p.airTarget * energy)
	t.ends[0] = 1
	t.active = 1
	t.canExtend = false
	t.cap = p.cap
	t.zero = 0
	if t.peak < 1e-12 {
		return nil
	}
	// The estimate only seeds the search for the exact threshold.
	sixteenThirds := float32(16) / 3
	zero := int(clamp64(math.Ceil(float64(210+float32(sixteenThirds*fastLog2(t.peak/0.5946)))), -129, maxExponent))
	for zero > -129 && float32(t.peak*inverseStep(zero-1)) < 0.5945 {
		zero--
	}
	for zero < maxExponent && float32(t.peak*inverseStep(zero)) >= 0.5945 {
		zero++
	}
	t.zero = zero
	t.canExtend = t.hasNext()
	return nil
}

func (t *bandTable) hasNext() bool {
	s := t.zero - t.active
	return t.active < maxSteps && s >= minExponent && float32(t.peak*inverseStep(s)) <= maxScaled
}

func (t *bandTable) end() int { return t.start + len(t.lines) }

// normalBits returns the bits of the normal candidate at an exponent.
func (t *bandTable) normalBits(s int) (int, bool) {
	k := max(t.zero-s, 0)
	if k >= t.active {
		return 0, false
	}
	if k == 0 {
		return int(t.candidates.bits[0]), true
	}
	return int(t.candidates.bits[t.ends[k-1]]), true
}

// cost returns the price of a candidate. The hole penalty has a price of its
// own, which is limited by cap.
func (t *bandTable) cost(i int, lambda float32) float32 {
	b, distortion := t.candidates.bits[i], t.candidates.distortion[i]
	if t.metric.penalty == 0 {
		return fma32(lambda, b, distortion)
	}
	lp := min(lambda, t.cap)
	return fma32(lp, b+t.candidates.penalty[i], fma32(lambda-lp, b, distortion))
}

// extend adds steps until two of them cost less than the price.
func (t *bandTable) extend(price float32, p *quantProfile) { t.build(price, p, nil, 0) }

// waveform holds the distortion of the waveform at each step, which decides
// where a table stops at any price.
type waveform [maxSteps]float32

// precompute adds steps before the price is known. An estimate that is too
// high leaves steps for selectDepth to add, and one that is too low adds
// steps that selectDepth removes. Zero means that there is no estimate.
func (t *bandTable) precompute(estimate float32, p *quantProfile, w *waveform) {
	t.build(estimate, p, w, 0)
}

// selectDepth shortens or extends a precomputed table to suit the price.
func (t *bandTable) selectDepth(price float32, w *waveform, p *quantProfile) {
	depth := t.active
	if t.metric.penalty == 0 && t.candidates.distortion[0] < price {
		depth = 1
	} else {
		below := 0
		for k := 1; k < t.active; k++ {
			if w[k] < price {
				if below++; below == 2 {
					depth = k + 1
					break
				}
			}
		}
		if below < 2 && t.canExtend {
			t.build(price, p, nil, below)
			return
		}
	}
	if depth < t.active {
		t.active = depth
		t.candidates.truncate(int(t.ends[depth-1]))
		t.canExtend = true
	}
}

func (t *bandTable) scaleHoleCost(scale float32) {
	if t.metric.penalty <= 0 {
		return
	}
	t.holeCost = float32(t.holeCost * scale)
	t.metric.penalty = float32(t.metric.penalty * scale)
	for i, v := range t.candidates.penalty {
		// FLAME stores the sum of the bits and the penalty.
		b := t.candidates.bits[i]
		t.candidates.penalty[i] = (b + float32(scale*((b+v)-b))) - b
	}
}

func (t *bandTable) build(price float32, p *quantProfile, record *waveform, below int) {
	m := &t.metric
	if !t.canExtend || (t.active == 1 && m.penalty == 0 && t.candidates.distortion[0] < price) {
		return
	}
	// Invert the price once for each band, to reject values far from the
	// cutoff. The guard of one percent is wider than any rounding error.
	// NaN limits select the exact comparison.
	lower, upper := float32(math.NaN()), float32(math.NaN())
	if limit := price / m.weight; limit >= 1e-20 && limit <= 1e20 {
		stop := fastPow(limit, 1/p.exponent(limit))
		lower, upper = float32(stop*0.99), float32(stop*1.01)
	}
	// The candidates hold the noise and the energy until the end, when
	// measure converts all of them together.
	first := t.candidates.len()
	start := t.active
	firstAir := 14
	if t.short {
		firstAir = 27
	}
	air := p.airTarget > 0 && t.envelope > 0.01 && t.band >= firstAir
	needEnergy := m.blend != 0 || m.penalty != 0
	trim := t.last && !t.short
	fine := float32(t.mask * p.fine)
	end := min(t.zero-minExponent, maxSteps-1)
	t.canExtend = false
	for k := t.active; k <= end; k++ {
		step, inv := stepSize(t.zero-k), inverseStep(t.zero-k)
		bound := float32(t.peak * inv)
		if bound > maxScaled {
			break
		}
		adjust := roundAdjust[uint32(bound)&8191]
		peak, widePeak := int(bound+adjust), int(fma32(0.75, adjust, bound))
		normal, wide, hasWide := t.score(step, inv, peak, widePeak, trim, needEnergy)
		t.add(normal, k, roundNormal)
		if hasWide {
			t.add(wide, k, roundWide)
		}
		if air && peak <= 1 && normal.energy < float32(m.energy*0.90) {
			skip := peak == 1 && (!t.short || !t.last) &&
				t.airEnergy-normal.energy < float32(float32(0.49*step)*step)
			if !skip && t.peak >= 0.26792127/inv {
				var buf [maxBandLines]uint16
				q := buf[:len(t.lines)]
				for i, x := range t.powers {
					if float32(x*inv) >= roundLimits[0][0] {
						q[i] = 1
					}
				}
				changed := t.fillQuads(q, 0.26792127/inv, t.airEnergy/float32(step*step))
				if changed || peak != 0 {
					// Without a change the trimming can still differ.
					kind := roundNormal
					if changed {
						kind = roundFill
					}
					t.add(t.scoreFilled(q, step), k, kind)
				}
			}
		}
		t.ends[k] = uint8(t.candidates.len())
		t.active = k + 1
		// The stop test always uses the distortion of the waveform.
		if record != nil {
			if m.blend != 0 {
				record[k] = p.distortion(m, normal.noise)
			}
			if price == 0 && t.active == prefixSteps {
				t.canExtend = normal.noise >= fine && t.hasNext()
				break
			}
		}
		var cheap bool
		if x := float32(normal.noise * m.invMask); x < lower || x > upper {
			cheap = x < lower
		} else {
			cheap = p.distortion(m, normal.noise) < price
		}
		if cheap {
			if below++; below == 2 {
				t.canExtend = normal.noise >= fine && t.hasNext()
				break
			}
		}
		if normal.noise < fine {
			break
		}
	}
	measureCandidates(p, m, t.candidates.distortion[first:], t.candidates.penalty[first:])
	if record != nil && m.blend == 0 {
		// Without an envelope the normal candidate, which is the first of
		// its step, has the distortion of the waveform.
		for k := start; k < t.active; k++ {
			record[k] = t.candidates.distortion[t.ends[k-1]]
		}
	}
}

// add stores the noise and the energy in place of the final measures.
func (t *bandTable) add(s bandScore, k int, r rounding) {
	t.candidates.add(s.noise, s.energy, s.bits, selection{uint8(k), r})
}

// measureCandidatesGo replaces each noise by a distortion and each energy by
// a penalty.
func measureCandidatesGo(p *quantProfile, m *bandMetric, noise, energy []float32) {
	energy = energy[:len(noise)]
	for i, v := range noise {
		noise[i] = p.distortion(m, p.blended(m, v, energy[i]))
		energy[i] = p.penalty(m, energy[i])
	}
}

// quantizeLines writes signed values for normal or wide rounding.
func (t *bandTable) quantizeLines(inv, rho float32, dst []int16) {
	lines, powers := t.lines[:len(dst)], t.powers[:len(dst)]
	for i := range dst {
		v := float32(powers[i] * inv)
		a := roundAdjust[min(uint32(v), maxScaled)]
		q := int16(fma32(rho, a, v))
		if lines[i] < 0 {
			q = -q
		}
		dst[i] = q
	}
}

// writeNormal quantizes with normal rounding at any exponent. It reports
// false when the values are too large.
func (t *bandTable) writeNormal(s int, dst []int16) bool {
	if s >= t.zero {
		clear(dst)
		return true
	}
	inv := inverseStep(s)
	if float32(t.peak*inv) > maxScaled {
		return false
	}
	t.quantizeLines(inv, 1, dst)
	return true
}

func (t *bandTable) write(s selection, dst []int16) {
	e := t.zero - int(s.k)
	switch s.rounding {
	case roundNormal:
		t.writeNormal(e, dst)
	case roundWide:
		t.quantizeLines(inverseStep(e), 0.75, dst)
	case roundFill:
		step, inv := stepSize(e), inverseStep(e)
		var buf [maxBandLines]uint16
		q := buf[:len(dst)]
		for i, x := range t.powers {
			v := float32(x * inv)
			q[i] = uint16(v + roundAdjust[min(uint32(v), maxScaled)])
		}
		t.fillQuads(q, 0.26792127/inv, t.airEnergy/float32(step*step))
		for i, v := range q {
			dst[i] = signedLine(t.lines[i], v)
		}
	}
}

func signedLine(x float32, v uint16) int16 {
	if x < 0 {
		return -int16(v)
	}
	return int16(v)
}

// fillQuads sets more lines of a sparse band to one. It favours lines that
// complete a group of four. The dither depends only on the position, so it
// does not depend on the order of the search. It reports any change.
func (t *bandTable) fillQuads(q []uint16, threshold, target float32) bool {
	need := len(q) * 3 / 4
	if target < float32(need) {
		need = int(math.Round(float64(target)))
	}
	for _, v := range q {
		need -= int(v)
	}
	if need <= 0 {
		return false
	}
	// The scores are finite and not negative, so their bits have the order
	// of the scores. The line in the low word makes ties select the last line.
	var entries [maxBandLines]uint64
	count := 0
	var empty uint64
	offset := t.start % 4
	for i := 0; i < len(q); {
		end := min(i+4-(offset+i)%4, len(q))
		var present uint16
		for _, v := range q[i:end] {
			present += v
		}
		var sum float32
		if present == 0 {
			empty |= 1 << ((offset + i) / 4)
			for _, x := range t.powers[i:end] {
				if x >= threshold {
					sum += x
				}
			}
		}
		for j := i; j < end; j++ {
			x := t.powers[j]
			if q[j] != 0 || x < threshold {
				continue
			}
			h := t.seed ^ uint32(t.start+j)*2654435761
			h ^= h >> 16
			h *= 2246822519
			h ^= h >> 13
			dither := 1 + float32(0.25*(float32(float32(h&65535)/65536)-0.5))
			var score float32
			switch present {
			case 0:
				score = x + float32(1.05*(sum-x))
			case 1:
				score = float32(x * 4)
			default:
				score = float32(x * 4.75)
			}
			entries[count] = uint64(math.Float32bits(float32(score*dither)))<<32 | uint64(j)
			count++
		}
		i = end
	}
	if count <= need {
		for _, e := range entries[:count] {
			q[uint32(e)] = 1
		}
		return count != 0
	}
	for range need {
		best, top := 0, uint64(0)
		for i, e := range entries[:count] {
			if e > top {
				best, top = i, e
			}
		}
		line := int(uint32(top))
		q[line] = 1
		count--
		entries[best] = entries[count]
		group := (offset + line) / 4
		if empty&(1<<group) != 0 {
			empty &^= 1 << group
			for i, e := range entries[:count] {
				if (offset+int(uint32(e)))/4 == group {
					score := float32(math.Float32frombits(uint32(e>>32)) * 4)
					entries[i] = uint64(math.Float32bits(score))<<32 | e&0xffffffff
				}
			}
		}
	}
	return true
}
