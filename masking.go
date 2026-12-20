// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from FLAME flame_quant.h (fq_geom_init, fq_mask_model_ex).

package flame

import "math"

type bandEnergy struct{ energy, peak, floor, factor, cap float32 }

type spreadingBand struct {
	tonality tonality
	width    float32
	highGain float32
	start    int
	weights  []float32
}

// spreading blends the thresholds with a model of masking between bands.
type spreading struct {
	windows int
	bands   []spreadingBand
}

// barkScale uses float32, unlike the scale of the FFT partitions.
func barkScale(f float32) float32 {
	q := f / 7500
	return float32(13*float32(math.Atan(float64(float32(0.00076*f))))) +
		float32(3.5*float32(math.Atan(float64(float32(q*q)))))
}

// tonality caches the logarithms that depend only on the band width.
type tonality struct{ lines, noise, span float32 }

func newTonality(lines float32) tonality {
	noise := 0.58 + float32(math.Ln2*fastLog2(lines))
	tone := max(float32(0.7*lines), float32(1.3*noise))
	return tonality{lines, noise, fastLog2(tone / noise)}
}

// measure returns 0 for noise and 1 for a pure tone.
func (t *tonality) measure(peak, energy float32) float32 {
	if t.lines < 4 || energy <= 0 {
		return 0
	}
	return clamp32(fastLog2(float32(peak*t.lines)/float32(energy*t.noise))/t.span, 0, 1)
}

func newSpreading(c Config, short bool) *spreading {
	edges := c.bandEdges(short)
	hz := float32(c.sampleRate) / float32(2*edges[len(edges)-1])
	var offset float32
	switch per := c.perChannel(); {
	case per <= 48:
	case per <= 64:
		offset = -2
	default:
		offset = -3
	}
	center := func(b int) float32 {
		return barkScale(float32(0.5 * (float32(float32(edges[b])*hz) + float32(float32(edges[b+1])*hz))))
	}
	s := &spreading{windows: 1}
	if short {
		s.windows = 3
	}
	for b := range len(edges) - 1 {
		z := center(b)
		band := spreadingBand{
			tonality: newTonality(float32(edges[b+1] - edges[b])),
			width:    barkScale(float32(float32(edges[b+1])*hz)) - barkScale(float32(float32(edges[b])*hz)),
			highGain: pow32(10, float32(float32(0.1*offset)*clamp32((z-18)/5.5, 0, 1))),
			start:    -1,
		}
		// The cutoff leaves one contiguous interval around the band itself.
		for other := range len(edges) - 1 {
			dz := z - center(other)
			attenuation := float32(8 * dz)
			if dz < 0 {
				attenuation = float32(-20 * dz)
			}
			if attenuation >= 80 {
				continue
			}
			if band.start < 0 {
				band.start = other
			}
			band.weights = append(band.weights, pow32(10, float32(-0.1*attenuation)))
		}
		s.bands = append(s.bands, band)
	}
	return s
}

func (s *spreading) blend(data []bandEnergy, base, out *[maxBands]float32) {
	w := s.windows
	// The polynomial has a constant term other than one. Keep that factor
	// for windows without tonal attenuation.
	flat := fastExp2(0)
	var effective, shape, logBase [maxBands]float32
	for i := range data {
		d := &data[i]
		gain := flat
		if w == 1 && d.energy > 1e-20 {
			gain = fastExp2(float32(-0.3321928 * 8 * s.bands[i].tonality.measure(d.peak, d.energy)))
		}
		effective[i] = float32(d.energy * gain)
	}
	for i := range data {
		b := &s.bands[i/w]
		var sum float32
		j := b.start*w + i%w
		for _, weight := range b.weights {
			sum += float32(weight * effective[j])
			j += w
		}
		shape[i] = sum
	}
	var width, delta float32
	for i := range data {
		d, b := &data[i], &s.bands[i/w]
		shape[i] = float32(shape[i] * d.factor)
		if d.energy > d.floor && base[i] < d.energy {
			logBase[i] = fastLog2(base[i])
			if shape[i] > 0 {
				width += b.width
				delta += float32(b.width * (logBase[i] - fastLog2(max(shape[i], d.floor))))
			}
		}
	}
	scale := float32(1)
	if width > 0 {
		scale = fastExp2(delta / width)
	}
	for i := range data {
		d := &data[i]
		t := base[i]
		if d.energy > d.floor && base[i] < d.energy {
			local := max(float32(shape[i]*scale), d.floor)
			t = min(fastExp2(float32(0.6*logBase[i])+float32(0.4*fastLog2(local))), float32(d.energy*d.cap))
		}
		out[i] = float32(t * s.bands[i/w].highGain)
	}
}
