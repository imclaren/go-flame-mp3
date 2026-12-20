// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME psymodel.c. NOTICE.md lists its authors.

package flame

import "math"

// partitionBark keeps the float32 rounding points of LAME. A small change in
// a spreading weight can cross a threshold in combineMaskers.
func partitionBark(hz float32) float32 {
	f := float32(float64(max(hz, 0)) * 0.001)
	return float32(float64(13*math.Atan(0.76*float64(f))) + float64(3.5*math.Atan(float64(float32(f*f))/56.25)))
}

func spreadingFunction(distance float32) float32 {
	d := float32(distance * 1.5)
	if distance >= 0 {
		d = float32(distance * 3)
	}
	var notch float32
	if d >= 0.5 && d <= 2.5 {
		t := d - 0.5
		notch = float32(8 * (float32(t*t) - float32(2*t)))
	}
	x := float32(float64(d) + 0.474)
	level := float32(15.811389 + float64(7.5*float64(x)) - float64(17.5*math.Sqrt(1+float64(float32(x*x)))))
	if level <= -60 {
		return 0
	}
	return float32(math.Pow(10, float64(level+notch)/10)) / 0.6609193
}

// partition is a group of FFT bins about a third of a Bark wide.
type partition struct {
	lo, hi    int
	invBins   float32
	neighbors float32
	span      float32
	min       float32
	lower     float32
	demask    float32
	ath       float32
	first     int
	weights   []float32
	// divide replaces a division by the number of weights.
	divide uint32
}

type partitionEdge struct {
	index   int
	portion float32
}

// partitionLayout is the Bark layout of one FFT size.
type partitionLayout struct {
	parts []partition
	edges [2][]partitionEdge
}

var (
	tonalFactor  = [9]float32{1, 0.79433, 0.63096, 0.63096, 0.63096, 0.63096, 0.63096, 0.25119, 0.11749}
	nearDistance = [9]int32{2, 2, 2, 1, 1, 1, 0, 0, -1}
	combineEdges = [8]float32{
		1.154782, 1.3335215, 1.5399265, 1.7782794, 2.053525, 2.3713737, 2.7384195, 3.1622777,
	}
	combineFactors = [9]float32{
		1.33352, 1.35879, 1.38454, 1.39497, 1.40548, 1.3537, 1.30382, 1.22321, 1.14758,
	}
)

// energyAndPeak keeps the reduction order of the vectorised reference.
func energyAndPeak(v []float32) (sum, peak float32) {
	if len(v) < 4 {
		sum, peak = v[0], v[0]
		for _, x := range v[1:] {
			sum += x
			peak = max(peak, x)
		}
		return sum, peak
	}
	var a, b, c, d float32
	for ; len(v) >= 4; v = v[4:] {
		a += v[0]
		b += v[1]
		c += v[2]
		d += v[3]
		peak = max(peak, v[0], v[1], v[2], v[3])
	}
	sum = (a + b) + (c + d)
	for _, x := range v {
		sum += x
		peak = max(peak, x)
	}
	return sum, peak
}

// farMaskers adds two maskers only when they differ by less than 15 dB.
func farMaskers(x, y float32) float32 {
	high, low := max(x, y), min(x, y)
	if high < float32(31.622776*low) {
		high = x + y
	}
	return high
}

// combineLimit is the ratio of 5.6 dB from which maskers add up normally.
const combineLimit = 3.6517413

// combineMaskers applies the reinforcement of nearby maskers.
func combineMaskers(x, y float32, radius, distance int) float32 {
	if distance > radius {
		return farMaskers(x, y)
	}
	a, b := max(x, y), min(x, y)
	if a < float32(combineLimit*b) {
		i := 0
		for i < len(combineEdges) && a >= float32(b*combineEdges[i]) {
			i++
		}
		f := combineFactors[i]
		return float32((x + y) * float32(f*f))
	}
	return x + y
}

func newPartitionLayout(p *psyProfile, n int) *partitionLayout {
	rate := float32(p.config.sampleRate)
	hz := rate / float32(n)
	bark := func(bin float32) float32 { return partitionBark(float32(hz * bin)) }
	type span struct{ lo, hi int }
	var ranges []span
	for start := 0; start <= n/2; {
		end := start + 1
		base := bark(float32(start))
		for end <= n/2 && bark(float32(end))-base < 0.34 {
			end++
		}
		ranges = append(ranges, span{start, end})
		start = end
	}
	count := len(ranges)
	centers := make([]float32, count)
	widths := make([]float32, count)
	for i, r := range ranges {
		centers[i] = float32(0.5 * (bark(float32(r.lo)) + bark(float32(r.hi-1))))
		widths[i] = bark(float32(r.hi)-0.5) - bark(float32(r.lo)-0.5)
	}
	l := &partitionLayout{parts: make([]partition, count)}
	for i, r := range ranges {
		z := centers[i]
		size := r.hi - r.lo
		var snr, db float32
		if n == 1024 {
			db = float32(20 * (z/10 - 1))
		} else {
			snr = -8.25 + float32(3.75*max(z-13, 0))/11
			x := float32(7 * (z/12 - 1))
			k := float32(2.3)
			if x > 0 {
				k = 3.1
			}
			db = float32(x * (1 + float32(float32(math.Log1p(float64(abs32(x))))*k)))
		}
		if db > 6 {
			db = 30
		}
		db = max(db, -float32(p.config.kbps)/64)
		norm := pow32(10, float32(snr*0.1))
		first, last := -1, 0
		weights := make([]float32, count)
		for j := range weights {
			weights[j] = float32(float32(spreadingFunction(z-centers[j])*widths[j]) * norm)
			if weights[j] > 0 {
				if first < 0 {
					first = j
				}
				last = j
			}
		}
		center := partitionBark(float32(hz * float32(r.lo+size/2)))
		angle := float32(math.Pi*min(center, 15.5)) / 15.5
		ath := float32(math.Inf(1))
		for j := r.lo; j < r.hi; j++ {
			ath = min(ath, p.hearing(float32(hz*float32(j))))
		}
		lo, hi := max(i-1, 0), min(i+2, count)
		l.parts[i] = partition{
			lo: r.lo, hi: r.hi,
			invBins:   1 / float32(size),
			neighbors: float32(hi - lo),
			span:      float32(ranges[hi-1].hi - ranges[lo].lo - 1),
			first:     first,
			weights:   weights[first : last+1],
			divide:    uint32((65536 + last - first) / (last + 1 - first)),
			lower:     pow32(10, float32(-0.74*float32(count-i))/float32(count)),
			min:       float32(pow32(10, float32((db-8)*0.1)) * float32(size)),
			demask:    pow32(10, float32(1.25*(1-float32(math.Cos(float64(angle)))))-2.5),
			ath:       float32(pow32(10, float32((ath-20)*0.1)) * float32(size)),
		}
	}
	for s := range l.edges {
		bands := p.config.bandEdges(s == 1)
		size := float32(2 * bands[len(bands)-1])
		for _, end := range bands[1:] {
			bin := int(math.Round(float64(float32((float32(n) / size) * (float32(end) - 0.5)))))
			b := 0
			for ranges[b].hi <= min(bin, n/2) {
				b++
			}
			lo := float32(hz * float32(ranges[b].lo))
			hi := float32(hz * float32(min(ranges[b].hi, n/2)))
			portion := (float32(rate/size*float32(end)) - lo) / (hi - lo)
			l.edges[s] = append(l.edges[s], partitionEdge{b, clamp32(portion, 0, 1)})
		}
	}
	return l
}

type partitionMasks [64]mask

// maskHistory holds the two previous thresholds of each partition.
type maskHistory [64][2]float32

// maskers holds one value for each of up to four channels.
type maskers [4]float32

// mask spreads the energy of up to four spectra. A nil history selects the
// rules for short windows, which have no pre-echo control at this stage.
func (l *partitionLayout) mask(bins [][513]float32, scale float32, history []maskHistory, block blockType, out []partitionMasks) {
	var peaks, means [66]maskers
	var energies, weighted [64]maskers
	var radius [64][4]int32
	var prefix [65][4]uint32
	count := min(len(bins), 4)
	for ch := range count {
		x := &bins[ch]
		for i := range l.parts {
			p := &l.parts[i]
			energy, peak := energyAndPeak(x[p.lo:p.hi])
			energies[i][ch], peaks[i+1][ch] = energy, peak
			means[i+1][ch] = float32(energy * p.invBins)
		}
	}
	for i := range l.parts {
		p := &l.parts[i]
		for ch := range count {
			peak := max(peaks[i][ch], peaks[i+1][ch], peaks[i+2][ch])
			avg := means[i][ch] + means[i+1][ch] + means[i+2][ch]
			idx := 0
			if avg > 0 {
				ratio := float32(20*(float32(peak*p.neighbors)-avg)) / float32(avg*p.span)
				if ratio >= 8 {
					idx = 8
				} else if ratio > 0 {
					idx = int(ratio)
				}
			}
			radius[i][ch] = nearDistance[idx]
			weighted[i][ch] = float32(energies[i][ch] * tonalFactor[idx])
			prefix[i+1][ch] = prefix[i][ch] + uint32(idx)
		}
	}
	for i := range l.parts {
		p := &l.parts[i]
		end := p.first + len(p.weights)
		var sums maskers
		spreadMaskers(p.weights, weighted[p.first:end], i-p.first, count, &radius[i], &sums)
		for ch := range count {
			total := prefix[end][ch] - prefix[p.first][ch]
			avg := float32(0.5 * tonalFactor[(total*p.divide)>>16])
			t := float32(sums[ch] * avg)
			energy := energies[i][ch]
			if history != nil {
				h := &history[ch][i]
				prev, older := h[0], h[1]
				*h = [2]float32{t, prev}
				if prev > 0 {
					t = min(t, float32(2*prev))
				} else if block == blockShort {
					t = min(t, float32(energy*0.3))
				}
				if block == blockLong && older > 0 {
					t = min(t, float32(16*older))
				}
			}
			t = min(t, float32(float32(peaks[i+1][ch]*p.min)*avg), energy)
			out[ch][i] = mask{energy, float32(t * float32(p.lower*scale))}
		}
	}
}

// spreadMaskersGo adds the weighted maskers of each channel in order. The
// masker at the index self belongs to the partition itself. The radius is the
// distance up to which nearby maskers reinforce each other.
func spreadMaskersGo(weights []float32, m []maskers, self, channels int, radius *[4]int32, out *maskers) {
	m = m[:len(weights)]
	if channels == 1 {
		sum := float32(weights[0] * m[0][0])
		for k := 1; k < len(m); k++ {
			v := float32(weights[k] * m[k][0])
			if distance := max(self-k, k-self); distance > 2 {
				sum = farMaskers(sum, v)
			} else {
				sum = combineMaskers(sum, v, int(radius[0]), distance)
			}
		}
		out[0] = sum
		return
	}
	// The channels do not depend on each other, so the processor can overlap
	// their operations.
	w, x := weights[0], &m[0]
	a, b, c, d := float32(w*x[0]), float32(w*x[1]), float32(w*x[2]), float32(w*x[3])
	for k := 1; k < len(m); k++ {
		w, x := weights[k], &m[k]
		v0, v1, v2, v3 := float32(w*x[0]), float32(w*x[1]), float32(w*x[2]), float32(w*x[3])
		if distance := max(self-k, k-self); distance > 2 {
			a, b, c, d = farMaskers(a, v0), farMaskers(b, v1), farMaskers(c, v2), farMaskers(d, v3)
		} else {
			a = combineMaskers(a, v0, int(radius[0]), distance)
			b = combineMaskers(b, v1, int(radius[1]), distance)
			c = combineMaskers(c, v2, int(radius[2]), distance)
			d = combineMaskers(d, v3, int(radius[3]), distance)
		}
	}
	*out = maskers{a, b, c, d}
}

// stereo adjusts the mid and side thresholds to those of left and right.
func (l *partitionLayout) stereo(ch []partitionMasks, msfix, athScale float32) {
	for i := range l.parts {
		p := &l.parts[i]
		left, right := ch[0][i].threshold, ch[1][i].threshold
		m, s := ch[2][i], ch[3][i]
		mid, side := m.threshold, s.threshold
		if left <= float32(1.58*right) && right <= float32(1.58*left) {
			mid = max(mid, min(s.threshold, float32(p.demask*s.energy)))
			side = max(side, min(m.threshold, float32(p.demask*m.energy)))
		}
		floor := float32(p.ath * athScale)
		budget := float32(float32(max(min(left, right), floor)*2) * msfix)
		sum := max(mid, floor) + max(side, floor)
		if sum > budget {
			mid = min(mid, float32(max(mid, floor)*(budget/sum)))
			side = min(side, float32(max(side, floor)*(budget/sum)))
		}
		ch[2][i].threshold = min(mid, m.energy)
		ch[3][i].threshold = min(side, s.energy)
	}
}

// convert sums partitions into scalefactor bands and divides a partition at
// a band boundary in proportion. It writes every stride-th mask.
func (l *partitionLayout) convert(data *partitionMasks, short bool, out []mask, stride int) {
	edges := l.edges[0]
	if short {
		edges = l.edges[1]
	}
	i := 0
	var carry mask
	for b, e := range edges {
		v := carry
		carry = mask{}
		for ; i < e.index; i++ {
			v.energy += data[i].energy
			v.threshold += data[i].threshold
		}
		if i < len(l.parts) {
			d := data[i]
			v.energy += float32(e.portion * d.energy)
			v.threshold += float32(e.portion * d.threshold)
			carry = mask{float32((1 - e.portion) * d.energy), float32((1 - e.portion) * d.threshold)}
			i++
		}
		out[b*stride] = v
	}
}
