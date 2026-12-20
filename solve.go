// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from the price search of FLAME fq_frame_solve.

package flame

import (
	"errors"
	"math"
)

const (
	// maxUnitBits is the range of the twelve-bit part2_3_length field.
	maxUnitBits = 4095
	// maxGranuleBits limits both channels of a granule together.
	maxGranuleBits = 7680
)

var errBudget = errors.New("flame: no quantization fits the available bits")

func exp2f(x float64) float32 { return float32(math.Exp2(x)) }

// solver keeps the average changes of rate and distortion in refinement.
type solver struct{ rate, distortion float32 }

func newSolver() solver { return solver{1, 0.98} }

type frameCost struct {
	available int
	target    int
	future    []float32
}

func (b *frameCost) cap() int { return len(b.future) - 1 }

func (b *frameCost) value(bits int) float32 {
	return b.future[min((b.available-bits)/8, b.cap())]
}

// slope is the reduction of future distortion per bit at a reservoir level.
func (b *frameCost) slope(r int) float64 {
	n := b.cap()
	if n == 0 || r > n {
		return 0
	}
	k := min(r, n-r, 2)
	lo, hi := r-k, r+k
	if r == 0 {
		lo, hi = 0, min(n, 2)
	} else if r == n {
		lo, hi = max(n-2, 0), n
	}
	return float64((b.future[lo] - b.future[hi]) / float32((hi-lo)*8))
}

type priceSearch struct {
	frame  *quantFrame
	budget frameCost
	ratios solver
	floor  float64
	best   *trialFrame
	// These describe the best trial.
	bits, rawBits int
	cost          float32
}

// probe tries one price. It returns the remaining bytes when the trial fits.
func (s *priceSearch) probe(price float64) (int, bool) {
	if price < s.floor || price > 100 {
		return 0, false
	}
	if s.best != nil {
		s.frame.deepen(price)
	}
	t := s.frame.trialAt(price)
	raw := 0
	for i := range t.count {
		if t.units[i].bits > maxUnitBits {
			return 0, false
		}
		raw += t.units[i].bits
	}
	bits := int(fma32(float32(raw), s.ratios.rate, 0.5))
	if bits > s.budget.available {
		return 0, false
	}
	cost := fma32(t.distortion, s.ratios.distortion, s.budget.value(bits))
	if s.best == nil || cost < s.cost {
		s.best, s.bits, s.rawBits, s.cost = t, bits, raw, cost
	}
	return (s.budget.available - bits) / 8, true
}

func (s *priceSearch) coarse() {
	b := &s.budget
	x := s.frame.priceFor(b.target)
	r, ok := s.probe(x)
	if !ok {
		for step := 0.25; x < 40 && s.best == nil; step *= 1.5 {
			x += step
			s.probe(x)
		}
		return
	}
	scale := float64(s.ratios.rate) / float64(s.ratios.distortion)
	slope := b.slope(r)
	e := x - math.Log2(float64(slope*scale))
	if (r == b.cap() && slope > 1e-20 && e <= 0.16) || (r == 0 && (slope <= 1e-20 || e >= -0.16)) {
		return
	}
	if r > 0 && r < b.cap() && slope > 1e-20 {
		s.secant(x, e, scale)
		return
	}
	step := -0.25
	if s.bits > b.target {
		step = 0.25
	}
	for _, direction := range [2]float64{step, -step} {
		for {
			previous := s.best.price
			s.probe(previous + direction)
			if s.best.price == previous {
				break
			}
		}
		if s.best.price != x {
			break
		}
	}
	center := s.best.price
	s.probe(center - 0.125)
	s.probe(center + 0.125)
}

// secant moves the price towards the marginal value of the saved bits.
func (s *priceSearch) secant(x, e, scale float64) {
	b := &s.budget
	if math.Abs(e) < 0.16 {
		return
	}
	next := max(x-float64(0.65*clamp64(e, -0.75, 0.75)), s.floor)
	for range 2 {
		r, _ := s.probe(next)
		if r == 0 || r >= b.cap() {
			center := s.best.price
			for _, p := range [2]float64{center - 0.125, center + 0.125} {
				if math.Abs(p-x) > 0.03 {
					s.probe(p)
				}
			}
			return
		}
		slope := b.slope(r)
		if slope <= 1e-20 {
			return
		}
		f := next - math.Log2(float64(slope*scale))
		if math.Abs(f) < 0.16 {
			return
		}
		jump := float64(-0.65 * f)
		if float64((f-e)*(next-x)) > 1e-6 {
			jump = float64(-f*(next-x)) / (f - e)
		}
		y := max(next+clamp64(jump, -0.5, 0.5), s.floor)
		if math.Abs(y-next) < 0.05 || math.Abs(y-x) < 0.05 {
			return
		}
		x, e, next = next, f, y
	}
}

func (q *quantizedFrame) unitsFit() bool {
	for i := range q.count {
		if q.units[i].bits > maxUnitBits {
			return false
		}
	}
	return true
}

func (q *quantizedFrame) fits(available int) bool {
	if q.bits > available || !q.unitsFit() {
		return false
	}
	return q.count == 2 || (q.units[0].bits+q.units[1].bits <= maxGranuleBits &&
		q.units[2].bits+q.units[3].bits <= maxGranuleBits)
}

// deepen extends the tables when a price lies below their floor.
func (f *quantFrame) deepen(price float64) {
	if price < f.floor {
		f.floor -= 2
		p := newQuantProfile(f.config)
		f.tables.extendTables(f.floor, &p)
	}
}

// quantize selects a price, refines the coefficients and polishes the best
// frame. Call it in the order of the output.
func (s *solver) quantize(f *quantFrame, mode stereoMode, p plan, available int) (*quantizedFrame, error) {
	budget := frameCost{available, p.target, p.future}
	trial := *s
	q, err := trial.solve(f, mode, budget)
	if err != nil {
		return nil, err
	}
	// Some decoders read 32 bits from the start of the last unit. Solve
	// again with a reserve of four bytes when fewer would remain.
	for i := q.count - 1; i >= 0; i-- {
		last := q.units[i].bits
		if last == 0 {
			continue
		}
		if available-q.bits+last < 32 {
			budget.available -= 32
			budget.future = budget.future[min(budget.cap(), 4):]
			trial = *s
			f.helper.wait()
			if q, err = trial.solve(f, mode, budget); err != nil {
				return nil, err
			}
		}
		break
	}
	*s = trial
	return q, nil
}

func (s *solver) solve(f *quantFrame, mode stereoMode, budget frameCost) (*quantizedFrame, error) {
	floor := f.prices[0] - 4
	search := priceSearch{frame: f, budget: budget, ratios: *s, floor: floor}
	search.coarse()
	t := search.best
	if t == nil {
		t = f.trialAt(f.priceFor(budget.target))
	}
	best := f.realize(t, mode)
	price := best.price
	if search.best != nil && best.unitsFit() {
		if rate := float32(best.bits) / float32(search.rawBits); rate > 0.80 && rate < 1.20 {
			s.rate = float32(0.95*s.rate) + float32(0.05*rate)
		}
		if d := best.distortion / t.distortion; d > 0.75 && d < 1.15 {
			s.distortion = float32(0.95*s.distortion) + float32(0.05*d)
		}
	}
	if !best.fits(budget.available) {
		for step := 0.25; !best.fits(budget.available) && price < 100; step *= 1.5 {
			price = min(price+step, 100)
			best = f.realize(f.trialAt(price), mode)
		}
		if !best.fits(budget.available) {
			return nil, errBudget
		}
	} else if best.distortion > 1e-12 {
		best = f.adjust(best, mode, &budget, floor)
	}
	if f.priced != nil {
		f.priced(best.price)
	}
	f.polish(best, mode, budget.available, budget.future)
	return best, nil
}

// adjust tries a nearby price when the exact size changed the marginal value
// of the saved bits.
func (f *quantFrame) adjust(best *quantizedFrame, mode stereoMode, budget *frameCost, floor float64) *quantizedFrame {
	price := best.price
	left := (budget.available - best.bits) / 8
	slope := budget.slope(left)
	diff := math.Log2(slope) - price
	flat := left > 0 && left < budget.cap() && slope <= 1e-20
	var next float64
	switch {
	case left > budget.cap() || (left == budget.cap() && left > 0 && slope <= 1e-20):
		next = price - 0.125
	case slope > 1e-20 && ((left > 0 && diff < -0.50) || (left < budget.cap() && diff > 0.50)):
		next = price + clamp64(float64(0.8*diff), -0.30, 0.30)
	case flat && best.bits > budget.target:
		next = price + 0.125
	case flat:
		next = price - 0.125
	default:
		return best
	}
	for pass := range 2 {
		if next < floor {
			break
		}
		f.deepen(next)
		trial := f.realize(f.trialAt(next), mode)
		if trial.fits(budget.available) &&
			trial.distortion+budget.value(trial.bits) < best.distortion+budget.value(best.bits) {
			return trial
		}
		// A flat segment gives no marginal price. Try the other direction.
		if pass != 0 || !flat {
			break
		}
		if trial.bits > budget.target {
			next = price - 0.125
		} else {
			next = price + 0.125
		}
	}
	return best
}
