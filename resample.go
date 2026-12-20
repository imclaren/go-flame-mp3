// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME (util.c), modified 2026-12-20. See NOTICE.md.

package flame

import "math"

// Integer ratios use 33 taps centred on an input sample. Other ratios use 32
// taps with a phase between the two middle samples.
const (
	resampleHalf   = 16
	resamplePhases = 320
)

// downsampler converts the sample rate with LAME's Blackman-windowed sinc
// filter. It keeps the state of one stream.
type downsampler struct {
	filters  [][33]float32
	channels int
	input    uint64
	output   uint64
	// position is the source position in units of 1/output samples, relative
	// to the first sample after the retained left half of the filter.
	position uint64
	history  []float32
	pcm      []float32
}

func sincFilter(length int, offset, cutoff float64) [33]float32 {
	var taps [33]float32
	for i := 0; i <= length; i++ {
		x := clamp64((float64(i)-offset)/float64(length), 0, 1)
		window := 0.42 - float64(0.5*math.Cos(2*math.Pi*x)) + float64(0.08*math.Cos(4*math.Pi*x))
		angle := math.Pi * float64(length) * (x - 0.5)
		if angle == 0 {
			taps[i] = float32(cutoff)
		} else {
			taps[i] = float32(window * math.Sin(angle*cutoff) / angle)
		}
	}
	var sum float32
	for _, t := range taps {
		sum += t
	}
	for i := range taps {
		taps[i] /= sum
	}
	return taps
}

// newDownsampler returns nil when the rates are equal.
func newDownsampler(c Config) *downsampler {
	if c.inputRate == c.sampleRate {
		return nil
	}
	a, b := c.inputRate, c.sampleRate
	for b != 0 {
		a, b = b, a%b
	}
	phases := min(c.sampleRate/a, resamplePhases)
	cutoff := float64(c.sampleRate) / float64(c.inputRate)
	d := &downsampler{
		channels: int(c.channels),
		input:    uint64(c.inputRate),
		output:   uint64(c.sampleRate),
	}
	left := resampleHalf - 1
	if phases == 1 {
		left = resampleHalf
		d.filters = [][33]float32{sincFilter(32, 0, cutoff)}
	} else {
		for i := 0; i <= 2*phases; i++ {
			d.filters = append(d.filters, sincFilter(31, float64(i)/float64(2*phases)-0.5, cutoff))
		}
	}
	d.history = make([]float32, left*d.channels)
	return d
}

// convert returns the output that the new input completes. The result is
// valid until the next call.
func (d *downsampler) convert(input []float32, finish bool) []float32 {
	d.history = append(d.history, input...)
	if finish {
		// Complete the last centred windows without extending the signal.
		d.history = append(d.history, make([]float32, resampleHalf*d.channels)...)
	}
	d.pcm = d.pcm[:0]
	length := 32
	if len(d.filters) == 1 {
		length = 33
	}
	n := d.channels
	ready := uint64(max(len(d.history)/n-(length-1), 0))
	for d.position/d.output < ready {
		start := int(d.position/d.output) * n
		phase := (d.position%d.output*uint64(len(d.filters)-1) + d.output/2) / d.output
		taps := d.filters[phase][:length]
		samples := d.history[start : start+length*n]
		if n == 1 {
			var s float32
			for i, w := range taps {
				s = fma32(samples[i], w, s)
			}
			d.pcm = append(d.pcm, s)
		} else {
			var l, r float32
			for i, w := range taps {
				l = fma32(samples[2*i], w, l)
				r = fma32(samples[2*i+1], w, r)
			}
			d.pcm = append(d.pcm, l, r)
		}
		d.position += d.input
	}
	d.history = d.history[:copy(d.history, d.history[int(ready)*n:])]
	d.position -= ready * d.output
	return d.pcm
}
