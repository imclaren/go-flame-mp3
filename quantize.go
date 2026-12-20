// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME flame_quant.h and LAME quantize_pvt.c.

package flame

import "math/bits"

// unitTable holds the candidates of one channel in one granule.
type unitTable struct {
	block      blockType
	count      int
	lines      *[576]float32
	magnitudes [576]float32
	powers     [576]float32
	storage    [maxBands]bandTable
}

func (u *unitTable) bands() []bandTable { return u.storage[:u.count] }

// frameTables is large, so each encoder reuses its tables.
type frameTables struct {
	units [4]unitTable
	count int
}

func (f *frameTables) all() []unitTable { return f.units[:f.count] }

// tablePool keeps the tables that one encoder has finished with. It is a
// channel, because the parallel encoder takes and returns tables in
// different goroutines.
type tablePool chan *frameTables

func newTablePool() tablePool { return make(tablePool, maxInFlight+2) }

func (p tablePool) get() *frameTables {
	select {
	case f := <-p:
		return f
	default:
		return new(frameTables)
	}
}

func (p tablePool) put(f *frameTables) {
	select {
	case p <- f:
	default:
	}
}

// quantFrame is a frame that can be quantized at many prices.
type quantFrame struct {
	index    uint64
	config   Config
	tables   *frameTables
	curve    rateCurve
	prices   []float64
	center   float64
	floor    float64
	mainBits int
	helper   *helper
	// priced is called before the polishing, when the price is final.
	priced func(price float64)
}

// calibration corrects the estimates of the next frames.
type calibration struct {
	center     float64
	bits       float32
	distortion float32
}

func newCalibration() calibration { return calibration{0, 1.05, 1} }

func buildFrameTables(pool tablePool, c Config, index uint64, units []unit, p *quantProfile) (*frameTables, error) {
	f := pool.get()
	f.count = len(units)
	channels := int(c.channels)
	for i := range units {
		in, u := &units[i], &f.units[i]
		u.block, u.count, u.lines = in.block, in.count, in.lines
		offsets := c.offsets(in.block == blockShort)
		seed := uint32(index)*1664525 + 1013904223 + uint32((i/channels*2+i%channels)*37)
		for b := range u.bands() {
			t := &u.storage[b]
			lo, hi := offsets[b], offsets[b+1]
			t.start, t.band, t.short, t.last = lo, b, in.block == blockShort, b+1 == in.count
			t.seed = seed + uint32(b)*131
			t.lines, t.magnitudes, t.powers = in.lines[lo:hi], u.magnitudes[lo:hi], u.powers[lo:hi]
			if err := t.prepare(&in.bands[b], p); err != nil {
				return nil, err
			}
		}
	}
	return f, nil
}

// mayUpdateCalibration reports whether the output of this frame changes the
// calibration.
func (f *quantFrame) mayUpdateCalibration() bool { return f.index < 8 || f.index%4 == 0 }

// feedback gives steady high bands a preference for their previous state.
type feedback struct {
	known bool
	coded [2][22]bool
}

func (s *feedback) apply(f *quantFrame, steady [4]uint32) {
	if !s.known {
		return
	}
	for i := range f.tables.all() {
		u := &f.tables.units[i]
		for m := steady[i]; m != 0; m &= m - 1 {
			b := bits.TrailingZeros32(m)
			if b >= u.count {
				continue
			}
			scale := float32(1.35)
			if !s.coded[i%int(f.config.channels)][b] {
				one, down := float32(1), float32(1.175)
				scale = one / down
			}
			u.storage[b].scaleHoleCost(scale)
		}
	}
}

// observe keeps the history of channels that are short or silent.
func (s *feedback) observe(f *quantFrame, out *quantizedFrame) {
	s.known = true
	n := int(f.config.channels)
	edges := f.config.bandEdges(false)
	for ch := range n {
		u := &f.tables.units[n+ch]
		if u.block == blockShort {
			continue
		}
		for b := range u.count {
			coded := false
			for _, v := range out.units[n+ch].lines[edges[b]:edges[b+1]] {
				coded = coded || v != 0
			}
			s.coded[ch][b] = coded
		}
	}
}
