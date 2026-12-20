// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME flame_quant.h (fq_frame_points, fq_plan).

package flame

import (
	"errors"
	"math"
)

const (
	lookahead    = 48
	planStates   = maxReservoir + 1
	planInfinity = 1e30
)

var errPlan = errors.New("flame: the rate and distortion estimates exceed the range of the planner")

// ratePoint estimates the cost of one way to encode a frame.
type ratePoint struct {
	bits       int
	distortion float32
}

// rateCurve is ordered from most to fewest bits. Odd indexes hold
// interpolated points, which only the finest grids use.
type rateCurve []ratePoint

func newRateCurve(points []ratePoint) (rateCurve, error) {
	if len(points) < 1 || len(points) > 48 {
		return nil, errPlan
	}
	curve := make(rateCurve, 0, 2*len(points)-1)
	for i, p := range points {
		if !(p.distortion >= 0 && p.distortion < planInfinity) {
			return nil, errPlan
		}
		if i > 0 {
			a := points[i-1]
			if a.bits <= p.bits || a.distortion >= p.distortion {
				return nil, errPlan
			}
			d := float32(p.distortion * 0.5)
			if a.distortion != 0 {
				product := float32(a.distortion * p.distortion)
				if product > math.MaxFloat32 {
					return nil, errPlan
				}
				d = sqrt32(product)
			}
			curve = append(curve, ratePoint{a.bits - (a.bits-p.bits)/2, d})
		}
		curve = append(curve, p)
	}
	return curve, nil
}

// plan is the target for the current frame. Entry r of future is the
// expected cost of later frames when r bytes remain in the reservoir.
type plan struct {
	target int
	future []float32
}

func gridSpacing(offset, count, capacity int) int {
	switch {
	case capacity >= 256 && count > 18 && offset > 16:
		return 16
	case capacity >= 128 && count > 10 && offset > 8:
		return 8
	case capacity >= 64 && count > 5 && offset > 3:
		return 4
	}
	return 2
}

// expandGrid halves the spacing of a grid. An odd limit needs extrapolation.
func expandGrid(values, out *[planStates]float32, limit int) {
	last := limit / 2
	for i := range last {
		out[2*i] = values[i]
		out[2*i+1] = float32(0.5 * (values[i] + values[i+1]))
	}
	out[2*last] = values[last]
	if limit%2 != 0 {
		if last == 0 {
			out[limit] = values[0]
		} else {
			out[limit] = values[last] + float32(0.5*(values[last]-values[last-1]))
		}
	}
}

// planStep finds the best choice for one frame at each reservoir level. Each
// choice moves to another level. A deficit rounds away from zero, so that a
// choice is affordable only when its whole cost fits.
func planStep(curve rateCurve, main, spacing int, next *[planStates]float32, out []float32) {
	limit := len(out) - 1
	// Saturate the costs once here, instead of in every lookup.
	for i := limit + 1; i <= 2*limit; i++ {
		next[i] = next[limit]
	}
	for i := range out {
		out[i] = planInfinity
	}
	shiftBits, stride := 4, 1
	switch spacing {
	case 4:
		shiftBits, stride = 5, 2
	case 8:
		shiftBits, stride = 6, 2
	case 16:
		shiftBits, stride = 7, 2
	}
	previous := math.MinInt
	for i := 0; i < len(curve); i += stride {
		p := curve[i]
		shift := (main - p.bits) >> shiftBits
		if shift == previous {
			continue
		}
		previous = shift
		start := max(-shift, 0)
		if start > limit {
			continue
		}
		offset := min(max(shift, 0), limit)
		dst := out[start:]
		addMin(dst, next[offset:offset+len(dst)], p.distortion)
		if spacing > 2 && shift >= limit {
			break
		}
	}
	// When even the cheapest choice does not fit, extrapolate its distortion
	// and leave the reservoir empty.
	last := curve[len(curve)-1]
	inv := 4 / float32(max(last.bits, 1))
	for r, v := range out {
		if v < planInfinity {
			break
		}
		deficit := last.bits - main - 8*spacing*r
		out[r] = float32(last.distortion*(1+float32(float32(deficit)*inv))) + next[0]
	}
}

// addMinGo sets each dst[i] to the smaller of dst[i] and cost + src[i].
func addMinGo(dst, src []float32, cost float32) {
	src = src[:len(dst)]
	for i, v := range dst {
		dst[i] = min(v, cost+src[i])
	}
}

// forecast returns the expected cost of the later frames of the window for
// each number of bytes that the current frame can leave in the reservoir. It
// does not depend on the bytes that are in the reservoir now. The clock
// stands before the current frame, whose curve has the index 0. The last
// price sets the value of bits after the window.
func forecast(clock slots, capacity int, curve func(int) rateCurve, lastPrice float64) ([]float32, error) {
	const n = lookahead + 1
	price := float32(math.Exp2(lastPrice))
	if !(price >= 0 && price < planInfinity/4096) {
		return nil, errPlan
	}
	var main [n]int
	for i := range main {
		_, size := clock.advance()
		main[i] = clock.mainBits(size)
	}
	var a, b [planStates]float32
	next, out := &a, &b
	spacing := gridSpacing(n-1, n, capacity)
	unit := float32(-price * float32(8*spacing))
	for i := range capacity/spacing + 1 {
		next[i] = float32(unit * float32(i))
	}
	for i := n - 1; i > 0; i-- {
		if finer := gridSpacing(i, n, capacity); finer < spacing {
			spacing = finer
			expandGrid(next, out, capacity/spacing)
			next, out = out, next
		}
		planStep(curve(i), main[i], spacing, next, out[:capacity/spacing+1])
		next, out = out, next
	}
	// The current decision always uses single bytes.
	expandGrid(next, out, capacity)
	return append([]float32(nil), out[:capacity+1]...), nil
}

// plan selects the size of the current frame.
func (f *frameBudget) plan(curve rateCurve, future []float32) plan {
	best, saved := float32(planInfinity), 0
	for _, p := range curve {
		left := f.available - p.bits
		if left < 0 {
			continue
		}
		level := min(left/8, f.capacity)
		if cost := p.distortion + future[level]; cost < best {
			best, saved = cost, level
		}
	}
	return plan{target: f.available - 8*saved, future: future}
}
