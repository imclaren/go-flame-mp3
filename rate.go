// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME fq_proxy_frame_batch and fq_frame_points.

package flame

import (
	"math"
	"math/bits"
)

// extendTables adds steps down to a price. It reports whether any table
// could still grow.
func (f *frameTables) extendTables(floor float64, p *quantProfile) bool {
	price := float32(math.Exp2(floor))
	grown := false
	for i := range f.all() {
		bands := f.units[i].bands()
		for b := range bands {
			if bands[b].canExtend {
				grown = true
				bands[b].extend(price, p)
			}
		}
	}
	return grown
}

// estimate sums the best candidate of every band at one price.
func (f *frameTables) estimate(price float64) (bits int, distortion float32) {
	lambda := float32(math.Exp2(price))
	for i := range f.all() {
		bands := f.units[i].bands()
		for b := range bands {
			t := &bands[b]
			best, cost := 0, t.cost(0, lambda)
			for j := 1; j < t.candidates.len(); j++ {
				if v := t.cost(j, lambda); v < cost {
					best, cost = j, v
				}
			}
			bits += int(t.candidates.bits[best])
			distortion += t.candidates.distortion[best]
		}
	}
	return bits, distortion
}

// observe updates the running ratios between real and estimated costs.
func (c *calibration) observe(f *quantFrame, out *quantizedFrame) {
	if !f.mayUpdateCalibration() || out.bits == 0 || out.distortion <= 0 {
		return
	}
	bits, distortion := f.tables.estimate(out.price)
	if bits > 32 {
		if r := float32(out.bits) / float32(bits); r > 0.70 && r < 1.50 {
			c.bits = float32(0.92*c.bits) + float32(0.08*r)
		}
	}
	if distortion > 1e-8 {
		if r := out.distortion / distortion; r > 0.50 && r < 2 {
			c.distortion = float32(0.92*c.distortion) + float32(0.08*r)
		}
	}
}

// sampleDistances are the steps in price from the centre, in both
// directions. The first eight upward and the first six downward prices use
// the same table depth as the centre, so one batch evaluates them.
var sampleDistances = [10]float64{0.5, 1, 1.5, 2, 2.5, 3, 5, 7, 9, 11}

const (
	batchUp     = 8
	batchDown   = 6
	batchCenter = batchUp + batchDown
	batchLanes  = 16
)

// batchTotals holds the estimates for a batch of prices. The last
// two lanes hold the centre.
type batchTotals struct {
	bits       [batchLanes]uint32
	distortion [batchLanes]float32
}

// batchPrices holds a price, its part up to the cap, and the rest. The array
// zero is the rest for a band without a cap.
type batchPrices struct{ lambda, lp, delta, zero [batchLanes]float32 }

func (f *frameTables) estimateBatch(center float64, limit float32) *batchTotals {
	var prices batchPrices
	for i := range batchLanes {
		price := center
		if i < batchUp {
			price += sampleDistances[i]
		} else if i < batchCenter {
			price -= sampleDistances[i-batchUp]
		}
		l := float32(math.Exp2(price))
		prices.lambda[i] = l
		prices.lp[i] = min(l, limit)
		prices.delta[i] = l - prices.lp[i]
	}
	out := new(batchTotals)
	for i := range f.all() {
		bands := f.units[i].bands()
		for b := range bands {
			t := &bands[b]
			capped := t.metric.penalty != 0 && prices.lambda[batchUp-1] > limit
			batchBand(&prices, &t.candidates, capped, out)
		}
	}
	return out
}

// batchBandGo adds the best candidate of one band at each price of a batch.
func batchBandGo(p *batchPrices, c *candidates, capped bool, out *batchTotals) {
	// The costs are not negative, so their bits have the order of the costs.
	// With the index in the low word, the smallest key belongs to the first of
	// the cheapest candidates. This needs no branches, which the processor
	// would often predict wrongly.
	distortion := c.distortion
	penalty, size := c.penalty[:len(distortion)], c.bits[:len(distortion)]
	for j := 0; j < batchLanes; j += 2 {
		lp0, lp1 := p.lambda[j], p.lambda[j+1]
		best0, best1 := uint64(math.MaxUint64), uint64(math.MaxUint64)
		if capped {
			lp0, lp1 = p.lp[j], p.lp[j+1]
			delta0, delta1 := p.delta[j], p.delta[j+1]
			for i, d := range distortion {
				b := size[i]
				sum := b + penalty[i]
				best0 = minKey(best0, costKey(fma32(lp0, sum, fma32(delta0, b, d)), i))
				best1 = minKey(best1, costKey(fma32(lp1, sum, fma32(delta1, b, d)), i))
			}
		} else {
			for i, d := range distortion {
				sum := size[i] + penalty[i]
				best0 = minKey(best0, costKey(fma32(lp0, sum, d), i))
				best1 = minKey(best1, costKey(fma32(lp1, sum, d), i))
			}
		}
		i0, i1 := uint32(best0), uint32(best1)
		out.bits[j] += uint32(size[i0])
		out.bits[j+1] += uint32(size[i1])
		out.distortion[j] += distortion[i0]
		out.distortion[j+1] += distortion[i1]
	}
}

// minKey returns the smaller key. The compiler can turn the function min into
// a branch, but not this calculation.
func minKey(a, b uint64) uint64 {
	d, borrow := bits.Sub64(a, b, 0)
	return b + d&-borrow
}

func costKey(cost float32, i int) uint64 {
	return uint64(math.Float32bits(cost))<<32 | uint64(uint32(i))
}

func (c *calibration) point(bits int, distortion float32, round bool) (ratePoint, error) {
	var half float32
	if round {
		half = 0.5
	}
	raw := fma32(float32(bits), c.bits, half)
	if raw >= 65536 {
		return ratePoint{}, errPlan
	}
	return ratePoint{int(raw), float32(distortion * c.distortion)}, nil
}

// sample measures the curve of rate against distortion around the centre
// price. The preview holds the batch when a worker has computed it.
func (f *quantFrame) sample(budget frameBudget, cal calibration, p *quantProfile, preview *batchTotals) error {
	main, limit := budget.mainBits, budget.mainBits+8*budget.capacity
	f.mainBits = main
	estimate := func(price float64, round bool) (ratePoint, error) {
		bits, distortion := f.tables.estimate(price)
		return cal.point(bits, distortion, round)
	}
	start, floor := cal.center, cal.center-3
	if preview == nil {
		preview = f.tables.estimateBatch(cal.center, p.cap)
	}
	lane := func(j int) (ratePoint, error) {
		return cal.point(int(preview.bits[j]), preview.distortion[j], j == batchCenter)
	}
	first, err := lane(batchCenter)
	if err != nil {
		return err
	}
	if first.bits > limit {
		for first.bits > limit && start < 40 {
			if first.bits > 2*limit {
				start += 4
			} else {
				start++
			}
			if first, err = estimate(start, true); err != nil {
				return err
			}
		}
	} else if first.bits == 0 && first.distortion > 0 {
		for start > -24 && first.bits == 0 {
			start -= 4
			if start < floor {
				deeper := min(start, floor-2)
				if f.tables.extendTables(deeper, p) {
					floor = deeper
				}
			}
			if first, err = estimate(start, true); err != nil {
				return err
			}
			if first.bits > limit {
				lo, hi := start, start+4
				start = hi
				for range 4 {
					mid := (lo + hi) * 0.5
					q, err := estimate(mid, true)
					if err != nil {
						return err
					}
					if q.bits > limit {
						lo = mid
					} else {
						hi = mid
						if q.bits > 0 {
							start = mid
						}
					}
				}
				if first, err = estimate(start, true); err != nil {
					return err
				}
				break
			}
		}
	}
	// The search may return to the original centre after it has extended the
	// tables. The old batch is stale in that case.
	if first.bits != 0 && start == cal.center && floor < start-3 {
		preview = f.tables.estimateBatch(cal.center, p.cap)
	}
	type priced struct {
		price float64
		point ratePoint
	}
	var below, above [10]priced
	down, up := 0, 0
	q := first
	for i, distance := range sampleDistances {
		if q.bits == 0 || q.bits >= limit {
			break
		}
		price := start - distance
		if price < floor {
			deeper := min(price, floor-2)
			if q.bits*2 >= main*3 || !f.tables.extendTables(deeper, p) {
				break
			}
			floor = deeper
		}
		if start == cal.center && i < batchDown {
			q, err = lane(i + batchUp)
		} else {
			q, err = estimate(price, false)
		}
		if err != nil {
			return err
		}
		below[down] = priced{price, q}
		down++
	}
	q = first
	for i, distance := range sampleDistances {
		if q.bits <= main/10 {
			break
		}
		price := start + distance
		if start == cal.center && i < batchUp {
			q, err = lane(i)
		} else {
			q, err = estimate(price, false)
		}
		if err != nil {
			return err
		}
		above[up] = priced{price, q}
		up++
	}
	points := make([]ratePoint, 0, down+up+1)
	prices := make([]float64, 0, down+up+1)
	add := func(s priced) {
		if n := len(points); n > 0 {
			if last := points[n-1]; s.point.bits >= last.bits || s.point.distortion <= last.distortion {
				return
			}
		}
		points = append(points, s.point)
		prices = append(prices, s.price)
	}
	for i := down - 1; i >= 0; i-- {
		add(below[i])
	}
	add(priced{start, first})
	for _, s := range above[:up] {
		add(s)
	}
	center := cal.center
	top := points[0].bits
	if top > main {
		center = prices[len(prices)-1] + 0.5
		for i, q := range points {
			if q.bits <= main {
				center = prices[i]
				break
			}
		}
	} else if len(points) > 1 && prices[0] < cal.center-1 && top > main/4 && top > points[1].bits*17/16 {
		center = prices[0]
	}
	f.curve, err = newRateCurve(points)
	f.prices, f.center, f.floor = prices, center, floor
	return err
}

// priceFor interpolates the price that gives a number of bits.
func (f *quantFrame) priceFor(bits int) float64 {
	prev, level := f.curve[0], f.prices[0]
	if bits >= prev.bits {
		return level
	}
	for i := 1; i < len(f.prices); i++ {
		next, l := f.curve[2*i], f.prices[i]
		if bits >= next.bits {
			weight := float64(prev.bits-bits) / float64(prev.bits-next.bits)
			return level + float64(weight*(l-level))
		}
		prev, level = next, l
	}
	return level
}
