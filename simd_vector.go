// SPDX-License-Identifier: LGPL-2.0-or-later

//go:build goexperiment.simd && (amd64 || arm64) && go1.27 && !go1.28

package flame

import "simd/archsimd"

// This file holds versions of the busiest loops that use the experimental
// simd package of Go 1.27. The operations and their order are the same as in
// the functions with the suffix Go, so the output is the same. The experiment
// has no promise of compatibility, so later versions of Go use the Go code.
//
// All operations here exist on amd64 with AVX2 and FMA. The variable vector
// reports whether the processor has them. It is a constant on arm64. The
// conversions use signed integers, because the unsigned ones need AVX-512.

type (
	f32x4 = archsimd.Float32x4
	u32x4 = archsimd.Uint32x4
)

func load4(s []float32) f32x4 { return archsimd.LoadFloat32x4Array((*[4]float32)(s)) }

func store4(v f32x4, s []float32) { v.StoreArray((*[4]float32)(s)) }

func splat(x float32) f32x4 { return archsimd.BroadcastFloat32x4(x) }

func addMin(dst, src []float32, cost float32) {
	if !vector {
		addMinGo(dst, src, cost)
		return
	}
	c := splat(cost)
	for len(dst) >= 8 && len(src) >= 8 {
		d, s := (*[8]float32)(dst), (*[8]float32)(src)
		store4(load4(d[:4]).Min(load4(s[:4]).Add(c)), d[:4])
		store4(load4(d[4:]).Min(load4(s[4:]).Add(c)), d[4:])
		dst, src = dst[8:], src[8:]
	}
	addMinGo(dst, src, cost)
}

func addRow(dst, src []float32) {
	if !vector {
		addRowGo(dst, src)
		return
	}
	for len(dst) >= 8 && len(src) >= 8 {
		d, s := (*[8]float32)(dst), (*[8]float32)(src)
		store4(load4(d[:4]).Add(load4(s[:4])), d[:4])
		store4(load4(d[4:]).Add(load4(s[4:])), d[4:])
		dst, src = dst[8:], src[8:]
	}
	addRowGo(dst, src)
}

func addPairMin(dst, a, b []float32) {
	if !vector {
		addPairMinGo(dst, a, b)
		return
	}
	for len(dst) >= 8 && len(a) >= 8 && len(b) >= 8 {
		d, x, y := (*[8]float32)(dst), (*[8]float32)(a), (*[8]float32)(b)
		store4(load4(d[:4]).Add(load4(x[:4]).Min(load4(y[:4]))), d[:4])
		store4(load4(d[4:]).Add(load4(x[4:]).Min(load4(y[4:]))), d[4:])
		dst, a, b = dst[8:], a[8:], b[8:]
	}
	addPairMinGo(dst, a, b)
}

func pairMin(dst, a, b []float32) {
	if !vector {
		pairMinGo(dst, a, b)
		return
	}
	for len(dst) >= 4 && len(a) >= 4 && len(b) >= 4 {
		store4(load4(a[:4]).Min(load4(b[:4])), dst[:4])
		dst, a, b = dst[4:], a[4:], b[4:]
	}
	pairMinGo(dst, a, b)
}

func combineCosts(a, b, c *[longLanes]float32, penalty float32, costs, best *[longLanes]float32) {
	if !vector {
		combineCostsGo(a, b, c, penalty, costs, best)
		return
	}
	p := splat(penalty)
	for i := 0; i < longLanes; i += 4 {
		v := load4(a[i : i+4]).Add(load4(b[i : i+4])).Add(load4(c[i : i+4]))
		store4(v, costs[i:i+4])
		store4(load4(best[i:i+4]).Min(v.Add(p)), best[i:i+4])
	}
}

func priceCandidates(c *candidates, lp, delta, none float32, costs []float32) {
	if !vector {
		priceCandidatesGo(c, lp, delta, none, costs)
		return
	}
	p, d, top := splat(lp), splat(delta), splat(none)
	distortion, penalty, bits := c.distortion[:len(costs)], c.penalty[:len(costs)], c.bits[:len(costs)]
	i := 0
	for ; i+4 <= len(costs); i += 4 {
		b := load4(bits[i : i+4])
		v := d.MulAdd(b, load4(distortion[i:i+4]))
		v = p.MulAdd(b.Add(load4(penalty[i:i+4])), v)
		store4(v.Min(top), costs[i:i+4])
	}
	for ; i < len(costs); i++ {
		costs[i] = min(none, fma32(lp, bits[i]+penalty[i], fma32(delta, bits[i], distortion[i])))
	}
}

func batchBand(p *batchPrices, c *candidates, capped bool, out *batchTotals) {
	if !vector {
		batchBandGo(p, c, capped, out)
		return
	}
	lps, deltas := &p.lambda, &p.zero
	if capped {
		lps, deltas = &p.lp, &p.delta
	}
	distortion := c.distortion
	penalty, bits := c.penalty[:len(distortion)], c.bits[:len(distortion)]
	for j := 0; j < batchLanes; j += 8 {
		lp0, lp1 := load4(lps[j:j+4]), load4(lps[j+4:j+8])
		delta0, delta1 := load4(deltas[j:j+4]), load4(deltas[j+4:j+8])
		d, b := splat(distortion[0]), splat(bits[0])
		s := splat(bits[0] + penalty[0])
		bestD0, bestD1, bestB0, bestB1 := d, d, b, b
		cost0 := lp0.MulAdd(s, delta0.MulAdd(b, d))
		cost1 := lp1.MulAdd(s, delta1.MulAdd(b, d))
		for i := 1; i < len(distortion); i++ {
			d, b = splat(distortion[i]), splat(bits[i])
			s = splat(bits[i] + penalty[i])
			v0 := lp0.MulAdd(s, delta0.MulAdd(b, d))
			v1 := lp1.MulAdd(s, delta1.MulAdd(b, d))
			m0, m1 := v0.Less(cost0), v1.Less(cost1)
			cost0, cost1 = cost0.Min(v0), cost1.Min(v1)
			bestD0, bestD1 = d.IfElse(m0, bestD0), d.IfElse(m1, bestD1)
			bestB0, bestB1 = b.IfElse(m0, bestB0), b.IfElse(m1, bestB1)
		}
		x, y := (*[8]uint32)(out.bits[j:]), (*[8]float32)(out.distortion[j:])
		archsimd.LoadUint32x4(x[:4]).Add(bestB0.ConvertToInt32().ToBits()).Store(x[:4])
		archsimd.LoadUint32x4(x[4:]).Add(bestB1.ConvertToInt32().ToBits()).Store(x[4:])
		store4(load4(y[:4]).Add(bestD0), y[:4])
		store4(load4(y[4:]).Add(bestD1), y[4:])
	}
}

// log2x4 is fastLog2.
func log2x4(x f32x4) f32x4 {
	v := x.ToBits().Add(archsimd.BroadcastUint32x4(0x004afb0d))
	e := v.ShiftAllRight(23).BitsToInt32().Sub(archsimd.BroadcastInt32x4(127)).ConvertToFloat32()
	m := v.And(archsimd.BroadcastUint32x4(0x7fffff)).Add(archsimd.BroadcastUint32x4(0x3f3504f3))
	f := m.BitsToFloat32().Sub(splat(1))
	f2 := f.Mul(f)
	p0 := f.MulAdd(splat(-0.72120845), splat(1.4427018))
	p1 := f.MulAdd(splat(-0.36641327), splat(0.47979388))
	p2 := f.MulAdd(splat(-0.20685811), splat(0.31840712))
	return f.MulAdd(f2.MulAdd(f2.MulAdd(p2, p1), p0), e)
}

// exp2x4 is fastExp2.
func exp2x4(x f32x4) f32x4 {
	valid := x.GreaterEqual(splat(-126))
	x = x.Min(splat(127))
	i := x.Add(splat(126)).ConvertToInt32()
	f := x.Sub(i.ConvertToFloat32().Sub(splat(126)))
	f2 := f.Mul(f)
	high := f2.MulAdd(splat(0.01367031), f.MulAdd(splat(0.051745), splat(0.24160436)))
	poly := f2.MulAdd(high, f.MulAdd(splat(0.6929729), splat(1.0000035)))
	scale := i.Add(archsimd.BroadcastInt32x4(1)).ToBits().ShiftAllLeft(23).BitsToFloat32()
	return poly.Mul(scale).Masked(valid)
}

func measureCandidates(p *quantProfile, m *bandMetric, noise, energy []float32) {
	if !vector {
		measureCandidatesGo(p, m, noise, energy)
		return
	}
	energy = energy[:len(noise)]
	high := p.high
	if high <= 0 {
		high = p.low
	}
	i := 0
	for ; i+4 <= len(noise); i += 4 {
		x, e := load4(noise[i:i+4]), load4(energy[i:i+4])
		if m.blend != 0 {
			x = p.blend4(m, x, e)
		}
		x = x.Mul(splat(m.invMask))
		exponent := splat(high).IfElse(x.Greater(splat(1)), splat(p.low))
		power := exp2x4(exponent.Mul(log2x4(x))).Masked(x.Greater(splat(0)))
		store4(power.Mul(splat(m.weight)), noise[i:i+4])
		store4(p.penalty4(m, e), energy[i:i+4])
	}
	measureCandidatesGo(p, m, noise[i:], energy[i:])
}

// blend4 is blended for a band with an envelope.
func (p *quantProfile) blend4(m *bandMetric, noise, energy f32x4) f32x4 {
	amplitude := splat(m.amplitude)
	deficit := amplitude.Sub(energy.Sqrt())
	env := deficit.Mul(deficit)
	env = env.Mul(splat(2.5)).IfElse(energy.Greater(splat(m.energy)), env)
	if p.highProfile {
		extra := deficit.Mul(amplitude).Sub(env).Mul(splat(0.72))
		env = env.Add(extra.Masked(deficit.Greater(splat(0))))
	}
	return noise.Mul(splat(1 - m.blend)).Add(env.Mul(splat(m.blend)))
}

// penalty4 is penalty.
func (p *quantProfile) penalty4(m *bandMetric, energy f32x4) f32x4 {
	if p.side || m.penalty == 0 {
		return f32x4{}
	}
	lost := log2x4(energy.Div(splat(m.energy))).Mul(splat(p.holeScale))
	lost = lost.Max(splat(0)).Min(splat(1))
	if p.holePower {
		lost = lost.Mul(lost.Sqrt())
	}
	hole := splat(m.penalty)
	v := hole.IfElse(energy.LessEqual(splat(m.floor)), lost.Mul(hole))
	return v.Masked(energy.Less(splat(m.energy)))
}

func scoreGroups(powers, mag []float32, p *smallParams, codes *smallCodes, sums *[2][4]float32) {
	if !vector {
		scoreGroupsGo(powers, mag, p, codes, sums)
		return
	}
	inv, one, two := splat(p.inv), splat(p.one), splat(p.two)
	step, level2 := splat(p.step), splat(p.level2)
	s0, s1 := load4(sums[0][:]), load4(sums[1][:])
	group := 0
	for ; len(powers) >= 4 && len(mag) >= 4 && group < len(codes); group++ {
		v := load4(powers[:4]).Mul(inv)
		a, b := v.GreaterEqual(one), v.GreaterEqual(two)
		d := load4(mag[:4]).Sub(level2.IfElse(b, step.Masked(a)))
		s0, s1 = s1, d.MulAdd(d, s0)
		codes[group] = packCodes(a, b)
		powers, mag = powers[4:], mag[4:]
	}
	if group%2 != 0 {
		s0, s1 = s1, s0
	}
	store4(s0, sums[0][:])
	store4(s1, sums[1][:])
}

// lookup4 loads the entries of a table that the lanes of i select.
func lookup4(table *[8192]float32, i u32x4) f32x4 {
	x := i.ReshapeToUint64s()
	a, b := x.GetElem(0), x.GetElem(1)
	v := splat(table[a&8191])
	v = v.SetElem(1, table[a>>32&8191])
	v = v.SetElem(2, table[b&8191])
	return v.SetElem(3, table[b>>32&8191])
}

func scoreLargeGroups(powers, mag []float32, step, inv float32, book *packedBook, out *largeSums) {
	if !vector {
		scoreLargeGroupsGo(powers, mag, step, inv, book, out)
		return
	}
	scale, size := splat(inv), splat(step)
	limit := archsimd.BroadcastUint32x4(15)
	s0, s1 := load4(out.noise[0][:]), load4(out.noise[1][:])
	cost, energy := out.cost, out.energy
	group := 0
	for ; len(powers) >= 4 && len(mag) >= 4; group++ {
		v := load4(powers[:4]).Mul(scale)
		q := v.Add(lookup4(&roundAdjust, v.ConvertToInt32().ToBits())).ConvertToInt32().ToBits()
		y := lookup4(&pow43, q).Mul(size)
		x := q.Min(limit).ReshapeToUint64s()
		a, b := x.GetElem(0), x.GetElem(1)
		cost += book[uint8(a<<4|a>>32)] + book[uint8(b<<4|b>>32)]
		d := load4(mag[:4]).Sub(y)
		s0, s1 = s1, d.MulAdd(d, s0)
		y0, y1, y2, y3 := y.GetElem(0), y.GetElem(1), y.GetElem(2), y.GetElem(3)
		energy = fused(y3, y3, fused(y2, y2, fused(y1, y1, fused(y0, y0, energy))))
		powers, mag = powers[4:], mag[4:]
	}
	if group%2 != 0 {
		s0, s1 = s1, s0
	}
	store4(s0, out.noise[0][:])
	store4(s1, out.noise[1][:])
	out.cost, out.energy = cost, energy
}

func windowSums(x *[512]float32, s, t *[16]float32) {
	if !vector {
		windowSumsGo(x, s, t)
		return
	}
	for r := 0; r < 16; r += 4 {
		var a, b f32x4
		for i := range 8 {
			w := load4(tapColumns[i][r : r+4])
			a = w.MulAdd(load4(x[(r+64*i)&511:][:4]), a)
			b = w.MulAdd(reverse4(load4(x[(507-r-64*i)&511:][:4])), b)
		}
		for i := range 8 {
			w := load4(tapColumns[8+i][r : r+4])
			a = w.MulAdd(reverse4(load4(x[(27-r+64*i)&511:][:4])), a)
			b = w.MulAdd(load4(x[(480+r-64*i)&511:][:4]).Neg(), b)
		}
		store4(a, s[r:r+4])
		store4(b, t[r:r+4])
	}
}

// far4 is farMaskers.
func far4(x, y f32x4) f32x4 {
	ratio := splat(31.622776)
	both := x.Less(y.Mul(ratio)).And(y.Less(x.Mul(ratio)))
	return x.Add(y).IfElse(both, x.Max(y))
}

func spreadMaskers(weights []float32, m []maskers, self, channels int, radius *[4]int32, out *maskers) {
	if !vector {
		spreadMaskersGo(weights, m, self, channels, radius, out)
		return
	}
	m = m[:len(weights)]
	near := archsimd.LoadInt32x4Array(radius)
	sum := splat(weights[0]).Mul(load4(m[0][:]))
	for k := 1; k < len(m); k++ {
		v := splat(weights[k]).Mul(load4(m[k][:]))
		far := far4(sum, v)
		distance := max(self-k, k-self)
		if distance > 2 {
			sum = far
			continue
		}
		high, low := sum.Max(v), sum.Min(v)
		factor := splat(combineSquares[0])
		for i, edge := range combineEdges {
			factor = splat(combineSquares[i+1]).IfElse(high.GreaterEqual(low.Mul(splat(edge))), factor)
		}
		factor = splat(1).IfElse(high.GreaterEqual(low.Mul(splat(combineLimit))), factor)
		outside := archsimd.BroadcastInt32x4(int32(distance)).Greater(near)
		sum = far.IfElse(outside, sum.Add(v).Mul(factor))
	}
	store4(sum, out[:])
}

// combineSquares holds the squares of combineFactors.
var combineSquares = func() (out [9]float32) {
	for i, f := range combineFactors {
		out[i] = float32(f * f)
	}
	return out
}()
