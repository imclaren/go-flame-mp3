// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME encoder.c and reservoir.c.
// Copyright (c) 1999-2000 Mark Taylor.

package flame

import "fmt"

// maxReservoir is the range of the nine-bit main_data_begin field.
const maxReservoir = 511

// decoderBuffer is FLAME's default limit of 7680 bits per granule, in bytes.
const decoderBuffer = 1920

// frameBudget is the space available for the next frame.
type frameBudget struct {
	padded bool
	// mainBits is the space after the header and the side information.
	mainBits int
	// capacity limits borrowing and saving, in bytes.
	capacity int
	// available is mainBits plus the usable part of the reservoir.
	available int
}

// settlement tells the bitstream writer how to place a frame.
type settlement struct {
	mainDataBegin int
	drainPre      int
	drainPost     int
	remaining     int
}

// slots is the integer clock that decides which frames have a padding byte.
// It leaves the first frame unpadded.
type slots struct {
	config   Config
	fraction int
	lag      int
}

func (s *slots) advance() (padded bool, size int) {
	size = s.config.FrameBytes()
	if s.lag < s.fraction {
		padded = true
		size++
		s.lag += s.config.sampleRate
	}
	s.lag -= s.fraction
	return padded, size
}

// sideBytes is the size of the header and the side information.
func (c Config) sideBytes() int {
	if c.channels == Mono {
		return 21
	}
	return 36
}

func (s *slots) mainBits(size int) int { return 8 * (size - s.config.sideBytes()) }

// reservoir tracks the padding clock and the unused bytes of past frames.
type reservoir struct {
	slots slots
	saved int
}

func newReservoir(c Config) reservoir {
	f := 144000 * c.kbps % c.sampleRate
	return reservoir{slots: slots{c, f, f}}
}

func (r *reservoir) frame() frameBudget {
	s := r.slots
	padded, size := s.advance()
	b := frameBudget{padded: padded, mainBits: s.mainBits(size)}
	b.capacity = min(max(decoderBuffer-size, 0), maxReservoir)
	b.available = b.mainBits + 8*min(r.saved, b.capacity)
	return b
}

// commit charges the bits of a frame. It changes nothing on failure.
func (r *reservoir) commit(used int) (settlement, error) {
	f := r.frame()
	if used > f.available {
		return settlement{}, fmt.Errorf("flame: the frame needs %d bits, but only %d are available", used, f.available)
	}
	left := r.saved*8 + f.mainBits - used
	remaining := min(left/8, f.capacity)
	stuffing := left - remaining*8
	// Put as many whole stuffing bytes as possible in earlier frames.
	pre := min(stuffing/8, r.saved)
	s := settlement{r.saved - pre, pre * 8, stuffing - pre*8, remaining}
	r.saved = remaining
	r.slots.advance()
	return s, nil
}
