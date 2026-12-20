// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME and FLAME psymodel.c. NOTICE.md lists the authors.

package flame

// mask holds the energy and the masking threshold of a frequency band.
type mask struct{ energy, threshold float32 }

// channelData is the spectrum of one channel in one granule.
type channelData struct {
	block blockType
	// lines holds the MDCT coefficients grouped by scalefactor band. Short
	// blocks are ordered by band, then by window, then by frequency.
	lines *[576]float32
	masks [maxBands]mask
	xmin  [maxBands]float32
}

// stereoData compares the two ways of coding a stereo granule.
type stereoData struct {
	midSide [2][maxBands]mask
	// entropy is in left, right, mid, side order.
	entropy      [4]float32
	sideFraction float32
}

type granuleData struct {
	channels [2]channelData
	stereo   stereoData
}

// analysisFrame is the analysis of two granules.
type analysisFrame struct {
	granules  [2]granuleData
	athAdjust float32
}

var bandOffsets = func() (out [2][2][maxBands + 1]int) {
	for r, rate := range []int{44100, 48000} {
		for s, windows := range []int{1, 3} {
			edges := Config{sampleRate: rate}.bandEdges(s == 1)
			pos, i := 0, 0
			for b := range len(edges) - 1 {
				for range windows {
					pos += edges[b+1] - edges[b]
					i++
					out[r][s][i] = pos
				}
			}
		}
	}
	return out
}()

// offsets returns the position of each band in the grouped spectrum.
func (c Config) offsets(short bool) *[maxBands + 1]int {
	r, s := 0, 0
	if c.sampleRate == 48000 {
		r = 1
	}
	if short {
		s = 1
	}
	return &bandOffsets[r][s]
}

func (c Config) bandCount(short bool) int {
	if short {
		return 39
	}
	return 22
}

type pendingMasks struct {
	long, short  [4][maxBands]mask
	loudness     float32
	sideFraction float32
}

type blockDecision struct {
	block        blockType
	masks        [4][maxBands]mask
	entropy      [4]float32
	sideFraction float32
	loudness     float32
}

// The first FFT begins 224 samples before the first input sample. Each FFT
// gives the masks of the next granule and fixes the window of the previous.
const (
	analysisLead   = 224
	analysisNeeded = 1024 + 576
)

// model turns PCM into spectra and masking thresholds for one stream.
type model struct {
	profile     *psyProfile
	long, short *partitionLayout
	fft         *hartley
	fftShort    *hartley
	hearing     *hearingModel
	detectors   []detector
	partitions  []partitionMasks
	history     []maskHistory
	previous    blockType
	maskScale   float32
	// pending holds the masks of the next granule, and spare is reused.
	pending, spare *pendingMasks
	filters        [2]filterbank
	transforms     [2]mdct
	pcm            []float32
	resampler      *downsampler
	window         [2][1024]float32
}

func newModel(c Config) *model {
	p := newPsyProfile(c)
	n := int(c.channels)
	count := 1
	if n == 2 {
		count = 4
	}
	m := &model{
		profile:    p,
		long:       newPartitionLayout(p, 1024),
		short:      newPartitionLayout(p, 256),
		fft:        newHartley(1024),
		fftShort:   newHartley(256),
		hearing:    newHearingModel(p),
		detectors:  make([]detector, count),
		partitions: make([]partitionMasks, count),
		history:    make([]maskHistory, count),
		maskScale:  1,
		pending:    new(pendingMasks),
		spare:      new(pendingMasks),
		pcm:        make([]float32, analysisLead*n, (analysisNeeded+resampleHalf)*n),
		resampler:  newDownsampler(c),
	}
	for i := range count {
		for j := range m.detectors[i].peaks {
			m.detectors[i].peaks[j] = 10
		}
		for j := range m.history[i] {
			m.history[i][j] = [2]float32{1e20, 1e20}
		}
		for j := range maxBands {
			m.pending.long[i][j] = mask{1e20, 1e20}
			m.pending.short[i][j] = mask{1e20, 1e20}
		}
	}
	for ch := range n {
		m.filters[ch].gain = c.pcmGain()
		m.transforms[ch] = newMDCT(c)
	}
	return m
}

func (m *model) decide(offset int, d *blockDecision) {
	c := m.profile.config
	n := int(c.channels)
	gain := c.pcmGain()
	source := m.pcm[offset*n : (offset+1024)*n]
	for ch := range n {
		w := &m.window[ch]
		for i := range w {
			w[i] = float32(source[i*n+ch] * gain)
		}
	}
	pcm := m.window[:n]
	count := len(m.partitions)
	attacks := detectAttacks(m.detectors, pcm, m.profile.attack, m.profile.sideAttack)
	short := false
	for i := range count {
		short = short || attacks[i].short
	}
	block, next := blockTransition(m.previous, short)
	now := m.spare
	bins := m.fft.energy(pcm, 0)
	now.loudness = m.hearing.loudness(bins[:n])
	now.sideFraction = 0
	if n == 2 {
		var mid, side float32
		for _, x := range bins[2][11:] {
			mid += x
		}
		for _, x := range bins[3][11:] {
			side += x
		}
		if mid+side > 0 {
			now.sideFraction = side / (mid + side)
		}
	}
	for ch := range count {
		m.long.mask(bins[ch][:], m.maskScale, &m.history[ch], m.previous, &m.partitions[ch])
	}
	scale := float32(m.hearing.adjust * pow32(10, float32(0.1*m.profile.offset)))
	if !short && n == 2 {
		m.long.stereo(m.partitions, m.profile.msfix, scale)
	}
	for ch := range count {
		m.long.convert(&m.partitions[ch], false, now.long[ch][:], 1)
	}
	if short {
		for w := range 3 {
			bins := m.fftShort.energy(pcm, 192*(w+1))
			for ch := range count {
				m.short.mask(bins[ch][:], m.maskScale, nil, blockLong, &m.partitions[ch])
			}
			if n == 2 {
				m.short.stereo(m.partitions, m.profile.msfix, scale)
			}
			for ch := range count {
				m.short.convert(&m.partitions[ch], true, now.short[ch][w:], 3)
			}
		}
	} else {
		// Long blocks still need a short history for the pre-echo control
		// of a later attack. Derive it from the long FFT.
		for ch := range count {
			s := &now.short[ch]
			m.long.convert(&m.partitions[ch], true, s[:], 3)
			for i := 0; i < maxBands; i += 3 {
				s[i].threshold /= 64
				s[i+1], s[i+2] = s[i], s[i]
			}
		}
	}
	for ch := range count {
		attacks[ch].limitPreecho(&now.short[ch], &m.pending.short[ch])
	}
	m.previous = next

	old := m.pending
	m.pending, m.spare = now, old
	d.block = block
	d.sideFraction = old.sideFraction
	d.loudness = old.loudness
	if block == blockShort {
		d.masks = old.short
	} else {
		d.masks = old.long
	}
	if n == 2 {
		for ch := range d.entropy {
			d.entropy[ch] = perceptualEntropy(&d.masks[ch], block, m.maskScale)
		}
	}
}

func (m *model) frame() *analysisFrame {
	c := m.profile.config
	n := int(c.channels)
	var decisions [2]blockDecision
	m.decide(0, &decisions[0])
	m.decide(576, &decisions[1])
	// The last granule sets the masking adjustment of the next frame.
	var db float32
	switch c.kbps {
	case 160:
		db = -2
	case 192:
		db = -4
	case 224:
		db = -6
	case 256:
		db = -8
	case 320:
		db = -10
	}
	if decisions[1].block == blockShort {
		m.maskScale = pow32(10, float32(db*0.11))
	} else {
		m.maskScale = pow32(10, float32(db*0.1))
	}
	m.hearing.update(max(decisions[0].loudness, decisions[1].loudness))

	out := &analysisFrame{athAdjust: m.hearing.adjust}
	var bands subbands
	var raw [576]float32
	for g := range out.granules {
		d := &decisions[g]
		input := m.pcm[(analysisLead+576*g)*n:][:576*n]
		dst := &out.granules[g]
		for ch := range n {
			x := &dst.channels[ch]
			x.block = d.block
			x.masks = d.masks[ch]
			x.lines = new([576]float32)
			m.filters[ch].analyze(input, ch, n, &bands)
			m.transforms[ch].transform(&bands, d.block, &raw)
			if d.block != blockShort {
				*x.lines = raw
				continue
			}
			edges := c.bandEdges(true)
			i := 0
			for b := range len(edges) - 1 {
				for w := range 3 {
					for j := edges[b]; j < edges[b+1]; j++ {
						x.lines[i] = raw[3*j+w]
						i++
					}
				}
			}
		}
		if n == 2 {
			dst.stereo.midSide[0] = d.masks[2]
			dst.stereo.midSide[1] = d.masks[3]
			dst.stereo.entropy = d.entropy
			dst.stereo.sideFraction = d.sideFraction
		}
	}
	m.pcm = m.pcm[:copy(m.pcm, m.pcm[SamplesPerFrame*n:])]
	return out
}

// push consumes interleaved samples in signed 16-bit units and calls emit
// for each complete frame.
func (m *model) push(input []float32, emit func(*analysisFrame) error) error {
	if m.resampler != nil {
		input = m.resampler.convert(input, false)
	}
	return m.append(input, emit)
}

func (m *model) append(input []float32, emit func(*analysisFrame) error) error {
	size := analysisNeeded * int(m.profile.config.channels)
	for len(input) > 0 {
		take := min(size-len(m.pcm), len(input))
		m.pcm = append(m.pcm, input[:take]...)
		input = input[take:]
		if len(m.pcm) == size {
			if err := emit(m.frame()); err != nil {
				return err
			}
		}
	}
	return nil
}

// finish pads the remaining input with silence and drains the filter delay.
func (m *model) finish(emit func(*analysisFrame) error) error {
	n := int(m.profile.config.channels)
	if m.resampler != nil {
		if err := m.append(m.resampler.convert(nil, true), emit); err != nil {
			return err
		}
	}
	remaining := len(m.pcm)/n - analysisLead
	for range (remaining+SamplesPerFrame-1)/SamplesPerFrame + 1 {
		m.pcm = append(m.pcm, make([]float32, analysisNeeded*n-len(m.pcm))...)
		if err := emit(m.frame()); err != nil {
			return err
		}
	}
	return nil
}
