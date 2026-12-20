// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME presets.c, util.c, encoder.c and quantize_pvt.c.

package flame

import "math"

// psyProfile holds the psychoacoustic settings of a bitrate.
type psyProfile struct {
	config     Config
	attack     float32
	sideAttack float32
	msfix      float32
	offset     float32
	curve      float64
	cap        float32
	sideCap    float32
}

func newPsyProfile(c Config) *psyProfile {
	p := &psyProfile{config: c, msfix: 3.5}
	rate, per := c.kbps, c.perChannel()
	switch rate {
	case 32:
		p.curve, p.offset = 11, 15
	case 40, 48:
		p.curve, p.offset = 11, 10
	case 56:
		p.curve, p.offset = 11, 6
	case 64:
		p.curve, p.offset = 11, 2
	case 80:
		p.curve, p.offset = 8, 0
	case 96:
		p.curve, p.offset = 5.5, -1
	case 112:
		p.curve, p.offset = 4.5, -2
	case 128:
		p.curve, p.offset = 4, -3
	case 160:
		p.curve, p.offset = 3.5, -5
	case 192:
		p.curve, p.offset = 3, -7
	case 224:
		p.curve, p.offset = 2, -9
	case 256:
		p.curve, p.offset = 1, -10
	default:
		p.curve, p.offset = 0, -12
	}
	switch {
	case per <= 55:
		p.attack = 15
	case per <= 63:
		p.attack = 8
	case per == 64:
		p.attack = 6
	case rate <= 112:
		p.attack = 6.6
	case rate == 128:
		p.attack = 6.4
	case rate == 160:
		p.attack = 6
	case rate == 192:
		p.attack = 5.6
	default:
		p.attack = 5.2
	}
	switch {
	case rate <= 112:
		p.sideAttack = 145
	case rate == 128:
		p.sideAttack = 140
	case rate == 160:
		p.sideAttack = 135
	default:
		p.sideAttack = 125
	}
	if rate >= 160 {
		p.msfix = 1
	}
	p.cap = pow32(10, -0.9)
	if per <= 64 {
		p.cap = pow32(10, -1.2)
	}
	p.sideCap = pow32(10, -0.9)
	if per >= 33 && per <= 64 {
		p.sideCap = pow32(10, -0.8)
	}
	return p
}

// hearing returns the absolute threshold of hearing in decibels.
func (p *psyProfile) hearing(hz float32) float32 {
	f := float64(clamp32(float32(hz*0.001), 0.1, 24))
	a, b, f2 := f-3.4, f-8.7, float64(f*f)
	return float32(float64(3.64*math.Pow(f, -0.8)) -
		float64(6.8*math.Exp(-0.6*float64(a*a))) +
		float64(6*math.Exp(-0.15*float64(b*b))) +
		float64(float64((0.6+float64(0.04*p.curve))*0.001)*float64(f2*f2)))
}

type hearingBand struct {
	aboveFloor float32
	ath        float32
	factor     float32
	high       bool
}

// hearingModel adapts the threshold of hearing to the loudness of the input.
type hearingModel struct {
	weights    [512]float32
	bands      [2][]hearingBand
	floor      float32
	adjust     float32
	lastAdjust [2]float32
	limit      float32
	decay      float32
	spreading  [2]*spreading
}

func newHearingModel(p *psyProfile) *hearingModel {
	rate := float32(p.config.sampleRate)
	h := &hearingModel{
		adjust:     0.01,
		lastAdjust: [2]float32{-1, -1},
		limit:      1,
		decay:      pow32(10, -19200/rate),
		floor:      p.hearing(3410) - 100 + p.offset,
		spreading:  [2]*spreading{newSpreading(p.config, false), newSpreading(p.config, true)},
	}
	var total float32
	for i := range h.weights {
		h.weights[i] = pow32(10, float32(-0.1*p.hearing(float32(rate*float32(i+1))/1024)))
		total += h.weights[i]
	}
	for i := range h.weights {
		h.weights[i] /= total
	}
	for s := range h.bands {
		short := s == 1
		edges := p.config.bandEdges(short)
		last := edges[len(edges)-1]
		scale := rate / float32(2*last)
		for b := range len(edges) - 1 {
			lo, hi := edges[b], edges[b+1]
			ath := float32(math.Inf(1))
			for i := lo; i < hi; i++ {
				ath = min(ath, p.hearing(float32(float32(i)*scale)))
			}
			x := pow32(10, float32((ath-100+p.offset)*0.1))
			var db float32 = 0.5
			if short {
				x = float32(x * float32(hi-lo))
				switch {
				case b <= 2:
					db = -2
				case b <= 6:
					db = -1
				case b <= 11:
					db = -0.05
				}
			} else {
				switch {
				case b <= 6:
					db = -0.5
				case b <= 13:
					db = -0.25
				case b <= 20:
					db = -0.025
				}
			}
			h.bands[s] = append(h.bands[s], hearingBand{
				aboveFloor: float32(athLog2(x)*3.0103) - h.floor,
				factor:     pow32(10, float32(db*0.1)),
				high:       lo*p.config.sampleRate >= 3000*2*last,
			})
		}
	}
	return h
}

func (h *hearingModel) loudness(energy [][513]float32) float32 {
	var sum float32
	for ch := range energy {
		var s float32
		for i, w := range h.weights {
			s += float32(energy[ch][i] * w)
		}
		sum += s
	}
	return sum / (float32(len(energy)) * (14752 * 14752 * 512))
}

func (h *hearingModel) update(loudness float32) {
	limit := min(float32(31.98*loudness)+0.000625, 1)
	if h.adjust >= limit {
		h.adjust = max(float32(h.adjust*(0.925+float32(0.075*limit))), limit)
	} else {
		h.adjust = max(h.adjust, min(limit, h.limit))
	}
	h.limit = limit
}

// thresholds computes the allowed noise energy of each band of a channel.
func (h *hearingModel) thresholds(p *psyProfile, g *channelData, masks *[maxBands]mask, side bool) {
	limit := p.cap
	if side {
		limit = p.sideCap
	}
	short := g.block == blockShort
	s, windows := 0, 1
	if short {
		s, windows = 1, 3
	}
	layout := h.bands[s]
	if h.lastAdjust[s] != h.adjust {
		ratio, db := float32(3.0103), float32(90.30873)
		slope := max(1+float32(athLog2(float32(h.adjust*h.adjust))*(ratio/db)), 0)
		for i := range layout {
			layout[i].ath = adjustedHearing(slope, layout[i].aboveFloor, h.floor)
		}
		h.lastAdjust[s] = h.adjust
	}
	var data [maxBands]bandEnergy
	var result [maxBands]float32
	n := p.config.bandCount(short)
	offsets := p.config.offsets(short)
	for i := range n {
		band := &layout[i/windows]
		lines := g.lines[offsets[i]:offsets[i+1]]
		m := &masks[i]
		floor := float32(band.ath * band.factor)
		perLine := floor / float32(len(lines))
		var peak, energy float32
		clipped := float32(epsilon64)
		for _, x := range lines {
			v := float32(x * x)
			peak = max(peak, v)
			energy += v
			clipped += min(v, perLine)
		}
		t := energy
		if energy >= floor {
			t = max(floor, clipped)
		}
		if m.energy > 1e-12 {
			t = max(t, float32(float32(energy*m.threshold)/m.energy*band.factor))
		}
		d := &data[i]
		*d = bandEnergy{energy: energy, peak: peak, floor: floor, factor: band.factor, cap: 1}
		if band.high {
			d.cap = limit
			if energy > band.ath {
				t = min(t, float32(energy*limit))
			}
		}
		t = max(t, float32(epsilon64))
		if short && i%3 != 0 && result[i-1] > t {
			t += float32((result[i-1] - t) * h.decay)
		}
		result[i] = t
	}
	h.spreading[s].blend(data[:n], &result, &g.xmin)
}

// athLog2 and adjustedHearing use the approximations of LAME's calc_xmin.
func athLog2(x float32) float32 {
	b := math.Float32bits(x)
	m := math.Float32frombits(b&0x7fffff | 0x3f800000)
	r := (m - 1) / (m + 1)
	q := float32(r * r)
	poly := 1 + float32(q*(float32(1.0/3.0)+float32(q*(0.2+q/7))))
	return float32(int32(b>>23)-127) + float32(float32(2.88539*r)*poly)
}

func adjustedHearing(slope, aboveFloor, floor float32) float32 {
	u := float32((float32(aboveFloor*slope) + floor + 90.30873 - 94.82445) * 0.3321928)
	whole := math.Floor(float64(u))
	f := u - float32(whole)
	p := 0.00961813 + float32(f*0.00133336)
	p = 0.05550411 + float32(f*p)
	p = 0.2402265 + float32(f*p)
	p = math.Ln2 + float32(f*p)
	p = 1 + float32(f*p)
	return float32(p * float32(math.Ldexp(1, int(whole))))
}

var (
	entropyLong = [21]float32{
		6.8, 5.8, 5.8, 6.4, 6.5, 9.9, 12.1, 14.4, 15, 18.9, 21.6, 26.9, 34.2, 40.2, 46.8, 56.5,
		60.7, 73.9, 85.7, 93.4, 126.1,
	}
	entropyShort = [12]float32{
		11.8, 13.6, 17.2, 32, 46.5, 51.3, 57.5, 67.1, 71.5, 84.6, 97.6, 130,
	}
)

// perceptualEntropy is LAME's pecalc_l and pecalc_s. It leaves out the last
// band, which has no scalefactor.
func perceptualEntropy(masks *[maxBands]mask, block blockType, scale float32) float32 {
	pe, weights, windows := float32(1124.23)/4, entropyLong[:], 1
	if block == blockShort {
		pe, weights, windows = float32(1236.28)/4, entropyShort[:], 3
	}
	for i := range len(weights) * windows {
		m := &masks[i]
		t := float32(m.threshold * scale)
		if t > 0 && m.energy > t {
			level := float32(10 * float32(math.Ln10))
			if m.energy <= float32(1e10*t) {
				level = float32(log10of2 * fastLog2(m.energy/t))
			}
			pe += float32(weights[i/windows] * level)
		}
	}
	return pe
}
