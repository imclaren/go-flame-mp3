// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME encoder.c, quantize.c, lame.c and FLAME flame_quant.h.

package flame

import "math"

type stereoMode uint8

const (
	modeMono stereoMode = iota
	modeLeftRight
	modeMidSide
)

// bandInput is the quantizer input for one scalefactor band.
type bandInput struct {
	// mask is the allowed noise energy, summed over the band.
	mask float32
	// weight multiplies the perceptual distortion.
	weight float32
	// holeCost is the penalty for quantizing an active band to zero.
	holeCost float32
	// envelope blends from waveform error at 0 to envelope error at 1.
	envelope float32
}

// unit is one channel of one granule. No bands means silence.
type unit struct {
	block blockType
	count int
	lines *[576]float32
	bands [maxBands]bandInput
}

// preparedFrame is the quantizer input for a frame.
type preparedFrame struct {
	mode  stereoMode
	units [4]unit
	// steady marks the high bands that receive feedback from the output.
	steady [4]uint32
}

type bandGeometry struct {
	tonality                           tonality
	width, bark, hz, weight, effective float32
}

// stereoProcessor selects the stereo mode of each frame and tunes its bands.
type stereoProcessor struct {
	profile      *psyProfile
	hearing      *hearingModel
	sideFraction float32
	started      bool

	per              int
	alpha, alphaBand float32
	sideMask         float32
	geometry         [2][]bandGeometry
	previous         [2][22]float32
	hasPrevious      [2]bool
}

func newStereoProcessor(c Config) *stereoProcessor {
	p := newPsyProfile(c)
	s := &stereoProcessor{profile: p, hearing: newHearingModel(p), per: c.perChannel()}
	stereo := c.channels == Stereo
	tilt := float32(0.5)
	s.alpha, s.alphaBand = 0.381, 0.381
	switch {
	case s.per <= 24:
		s.alpha, s.alphaBand, tilt = 0.25, 0.25, 1.6
	case s.per <= 32:
		s.alpha, s.alphaBand, tilt = 0.30, 0.2262, 1.5
	case s.per <= 40:
		s.alpha, s.alphaBand, tilt = 0.35, 0.2511, 1.2
	case s.per <= 48:
		s.alphaBand, tilt = 0.241, 1.2
		if stereo {
			tilt = 1
		}
	case s.per <= 64:
		s.alphaBand, tilt = 0.29, 0.8
		if stereo {
			tilt = 0.6
		}
	}
	switch {
	case s.per <= 24:
		s.sideMask = float32(math.Pow(10, -2.4))
	case s.per <= 48:
		s.sideMask = 0.001
	default:
		s.sideMask = float32(math.Pow(10, -3.6))
	}
	s.geometry = [2][]bandGeometry{newGeometry(c, false, tilt), newGeometry(c, true, tilt)}
	return s
}

func newGeometry(c Config, short bool, tilt float32) []bandGeometry {
	edges := c.bandEdges(short)
	last := edges[len(edges)-1]
	step := float32(c.sampleRate) / float32(2*last)
	cutoff := c.lowpassHz()
	var out []bandGeometry
	for b := range len(edges) - 1 {
		lo := float32(float32(edges[b]) * step)
		hi := float32(float32(edges[b+1]) * step)
		top := max(min(hi, cutoff), lo)
		n := float32(edges[b+1] - edges[b])
		g := bandGeometry{
			tonality: newTonality(n),
			width:    barkScale(hi) - barkScale(lo),
			bark:     barkScale(float32((lo + hi) * 0.5)),
			hz:       lo + float32(float32(0.5*n)*step),
		}
		if top > lo && edges[b+1] != last {
			g.effective = max(float32(math.Round(float64(float32(n*(top-lo))/(hi-lo)))), 1)
		}
		weight := barkScale(top) - barkScale(lo)
		if short {
			weight = float32(weight * float32(1.0/3.0))
		}
		center := max(barkScale(float32((lo+top)*0.5)), 0.5)
		g.weight = float32(weight * pow32(float32(center*0.1), tilt))
		out = append(out, g)
	}
	return out
}

// prepare takes ownership of the spectra in the frame.
func (s *stereoProcessor) prepare(f *analysisFrame) *preparedFrame {
	c := s.profile.config
	n := int(c.channels)
	mode, fraction := s.decide(f)
	if s.started {
		s.sideFraction = float32(0.96*s.sideFraction) + float32(0.04*fraction)
	} else {
		s.sideFraction, s.started = fraction, true
	}
	s.hearing.adjust = f.athAdjust
	out := &preparedFrame{mode: mode}
	for i := range f.granules {
		g := &f.granules[i]
		for ch := range n {
			x := &g.channels[ch]
			if mode == modeMidSide {
				if ch == 0 {
					var strength float32
					if c.highProfile() {
						strength = float32(0.28 * clamp32((s.sideFraction-0.002)/0.035, 0, 1))
					}
					convertMidSide(&g.channels[0], &g.channels[1], strength)
				}
				// Thresholds depend on the converted spectrum.
				s.hearing.thresholds(s.profile, x, &g.stereo.midSide[ch], ch == 1)
			} else {
				s.hearing.thresholds(s.profile, x, &x.masks, false)
			}
		}
		var mid [maxBands]float32
		hasMid := false
		for ch := range n {
			k := i*n + ch
			side := mode == modeMidSide && ch == 1
			hasMid = s.unit(&g.channels[ch], ch, side, &mid, hasMid, &out.steady[k], &out.units[k])
		}
	}
	return out
}

func (s *stereoProcessor) decide(f *analysisFrame) (stereoMode, float32) {
	if s.profile.config.channels == Mono {
		return modeMono, 0
	}
	var lr, ms, fraction float32
	matched, nearMono := true, true
	for i := range f.granules {
		g := &f.granules[i]
		matched = matched && g.channels[0].block == g.channels[1].block
		nearMono = nearMono && g.stereo.sideFraction < 0.05
		fraction += g.stereo.sideFraction
		for j := range 2 {
			lr += g.stereo.entropy[j]
			ms += g.stereo.entropy[j+2]
		}
	}
	fraction = float32(0.5 * fraction)
	if matched && (nearMono || ms <= lr) {
		return modeMidSide, fraction
	}
	return modeLeftRight, fraction
}

func convertMidSide(mid, side *channelData, strength float32) {
	for i := range mid.lines {
		l, r := mid.lines[i], side.lines[i]
		mid.lines[i] = float32((l + r) * invSqrt2)
		side.lines[i] = float32((l - r) * invSqrt2)
	}
	if mid.block == blockLong && strength > 0 {
		concentrate(mid.lines, strength)
		concentrate(side.lines, strength)
	}
}

// concentrate reduces diffuse high-frequency components in the presets for
// 64 and 80 kbit/s stereo. Each group spans eight lines.
func concentrate(lines *[576]float32, strength float32) {
	for group := range 50 {
		x := (*[8]float32)(lines[176+8*group:])
		var energy, peak float32
		for _, v := range x {
			energy += float32(v * v)
			peak = max(peak, abs32(v))
		}
		if energy < 1e-20 || float32(peak*peak) > float32(0.65*energy) {
			continue
		}
		threshold := float32(float32(strength*peak) * min(float32(group)/18, 1))
		var kept float32
		for i, v := range x {
			a := max(abs32(v)-threshold, 0)
			if v < 0 {
				a = -a
			}
			x[i] = a
			kept += float32(a * a)
		}
		gain := sqrt32(energy / kept)
		for i := range x {
			x[i] = float32(x[i] * gain)
		}
	}
}

// unit computes the band tuning of one channel. It stores the band energies
// in mid, and reports whether the channel is active. For a side channel,
// mid first supplies the energies of the mid channel.
func (s *stereoProcessor) unit(c *channelData, ch int, side bool, mid *[maxBands]float32, hasMid bool, steady *uint32, out *unit) bool {
	out.block = c.block
	out.lines = c.lines
	var total float32
	for _, x := range c.lines {
		if total += abs32(x); total > 1e-20 {
			break
		}
	}
	if total <= 1e-20 {
		return false
	}
	config := s.profile.config
	short := c.block == blockShort
	windows, low, layout := 1, 8, s.geometry[0]
	if short {
		windows, low, layout = 3, 12, s.geometry[1]
	}
	n := config.bandCount(short)
	offsets := config.offsets(short)
	if side && hasMid {
		// At low frequencies the mid signal masks the side 5 dB less.
		for i := range n {
			scale := float32(1)
			if i < low {
				scale = 0.316
			}
			c.xmin[i] = max(c.xmin[i], float32(float32(s.sideMask*scale)*mid[i]))
		}
	}
	// Separate the exponent of the frame level from that within a band.
	reference := float32(1)
	if s.alpha != s.alphaBand {
		var width, logSum float64
		for i := range n {
			if x := c.xmin[i]; x > 1e-20 {
				w := float64(layout[i/windows].width)
				width += w
				logSum += float64(w * math.Log(float64(x)))
			}
		}
		if width > 0 {
			reference = float32(math.Exp(float64(s.alpha-s.alphaBand) * (logSum / width)))
		}
	}
	out.count = n
	for i := range n {
		b := i / windows
		g := &layout[b]
		lines := c.lines[offsets[i]:offsets[i+1]]
		var energy float32
		for _, x := range lines {
			energy += float32(x * x)
		}
		mid[i] = energy
		weight, envelope := s.envelope(g, lines, energy, b, short, side)
		var kappa float32
		switch {
		case side:
			if !short && b >= 4 && b <= 14 && (s.sideFraction-0.02)/0.12 > 0.25 {
				if s.per <= 40 {
					kappa = 0.5
				} else if s.per <= 48 {
					kappa = 0.35
				}
			}
		case s.per >= 25 && s.per <= 32:
			kappa = 0.98
		default:
			kappa = 0.683
		}
		if s.per <= 64 && !short && g.bark > 14 && energy > c.xmin[i] && s.hasPrevious[ch] &&
			abs32(fastLog2((energy+1e-12)/(s.previous[ch][b]+1e-12))) < 1.5 {
			*steady |= 1 << b
		}
		out.bands[i] = bandInput{
			mask:     c.xmin[i],
			weight:   float32(weight * float32(reference*fastPow(c.xmin[i], s.alphaBand))),
			holeCost: float32(kappa * g.effective),
			envelope: envelope,
		}
	}
	s.hasPrevious[ch] = !short
	if !short {
		copy(s.previous[ch][:], mid[:22])
	}
	return true
}

func (s *stereoProcessor) envelope(g *bandGeometry, lines []float32, energy float32, b int, short, side bool) (weight, blend float32) {
	n := float32(len(lines))
	weight = g.weight
	air := s.profile.config.highProfile()
	if s.per <= 48 && (!side || air) && energy > 0 {
		first, slope := 17, float32(0.5)
		if air {
			first, slope = 14, 0.25
		}
		var amount float32
		if short && b >= 9 {
			amount = 0.55
		} else if !short && b >= first {
			amount = 0.65
			if s.per <= 32 {
				amount = 0.75
			}
			amount = float32(min(float32(float32(b-first+1)*slope), 1) * amount)
		}
		if amount > 0 {
			var peak float32
			for _, x := range lines {
				peak = max(peak, float32(x*x))
			}
			blend = float32(amount * (1 - g.tonality.measure(peak, energy)))
		}
	}
	if air && energy > 1e-20 && n >= 4 {
		var mass float32
		for _, x := range lines {
			mass += abs32(x)
		}
		density := clamp32(float32((float32(mass*mass)/float32(n*energy)-0.18)*2.2), 0, 1)
		slope, high, gain := float32(0.54), float32(1), float32(1)
		if side {
			slope, high, gain = 0.60, 1.25, 1.10
		}
		mix := float32((0.2 + float32(slope*density)) * min(g.hz/5000, 1))
		presence := float32(clamp32((g.hz-1200)/2500, 0, 1) * clamp32((8500-g.hz)/2700, 0, 1))
		blend = float32(max(blend, mix) * (1 - float32(0.35*presence)))
		weight = float32(weight * (1 + float32(0.38*presence)))
		if g.hz > 12000 {
			blend = max(blend, 0.65)
			weight = float32(weight * (1 + float32(min((g.hz-12000)/3000, 1)*high)))
		}
		weight = float32(weight * float32(gain*(1+float32(0.16*clamp32((g.hz-6500)/5000, 0, 1)))))
	}
	return weight, blend
}
