// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME newmdct.c (window_subband) and encoder.c.
// Copyright (c) 1999-2000 Takehiro Tominaga.

package flame

import "math"

// subbands holds eighteen time slots of 32 bands in ascending frequency.
type subbands [18][32]float32

// The first 480 samples of the delay line overlap the polyphase windows. The
// remaining 48 align the MDCT.
const filterDelay = 576 - 48

// filterbank is the MPEG-1 polyphase analysis of one channel.
type filterbank struct {
	gain float32
	// input holds the delay line, followed by the granule being analysed.
	input [filterDelay + 576]float32
}

// pcmGain is the input headroom of LAME's constant-bitrate presets. It
// depends on the total bitrate, even with two channels.
func (c Config) pcmGain() float32 {
	switch {
	case c.kbps <= 160:
		return 0.95
	case c.kbps == 192:
		return 0.97
	case c.kbps == 224:
		return 0.98
	}
	return 1
}

// analyze consumes 576 samples of one channel from interleaved input.
func (f *filterbank) analyze(pcm []float32, channel, stride int, out *subbands) {
	copy(f.input[:filterDelay], f.input[576:])
	for i := range 576 {
		f.input[filterDelay+i] = float32(pcm[i*stride+channel] * f.gain)
	}
	for slot := range out {
		polyphase((*[512]float32)(f.input[32*slot:]), &out[slot])
		if slot%2 == 1 {
			for i := 1; i < 32; i += 2 {
				out[slot][i] = -out[slot][i]
			}
		}
	}
}

// tapColumns holds the first sixteen columns of windowTaps as rows. The last
// lane is not used.
var tapColumns = func() (out [16][16]float32) {
	for r := range windowTaps {
		for i := range out {
			out[i][r] = windowTaps[r][i]
		}
	}
	return out
}()

// windowSumsGo computes the two sums of the first fifteen symmetric pairs.
func windowSumsGo(x *[512]float32, s, t *[16]float32) {
	// The inner loop covers independent sums, so the processor can overlap
	// their operations.
	*s, *t = [16]float32{}, [16]float32{}
	for i := range 8 {
		w := &tapColumns[i]
		for r := range 15 {
			s[r] = fma32(x[(r+64*i)&511], w[r], s[r])
			t[r] = fma32(x[(510-r-64*i)&511], w[r], t[r])
		}
	}
	for i := range 8 {
		w := &tapColumns[8+i]
		for r := range 15 {
			s[r] = fma32(x[(30-r+64*i)&511], w[r], s[r])
			t[r] = fma32(-x[(480+r-64*i)&511], w[r], t[r])
		}
	}
}

// polyphase uses the symmetry of the 512-tap window to pair its sums.
func polyphase(x *[512]float32, out *[32]float32) {
	var a [32]float32
	var s, t [16]float32
	windowSums(x, &s, &t)
	for r := range 15 {
		w := &windowTaps[r]
		u := float32(s[r] * w[16])
		a[2*r] = t[r] + u
		a[2*r+1] = float32((t[r] - u) * w[17])
	}

	v := float32(x[255] * centerTaps[0])
	for i := 1; i < 8; i++ {
		right := x[255+32*i]
		if i%2 != 0 {
			right = -right
		}
		v = fma32(x[255-32*i]+right, centerTaps[i], v)
	}
	var u float32
	for i := range 4 {
		u = fma32(x[239-64*i], centerTaps[i+8], u)
	}
	for i := range 3 {
		u = fma32(-x[303+64*i], centerTaps[i+12], u)
	}
	u -= x[495]
	u, v = u-v, u+v
	even, odd := a[14], a[15]-a[14]
	a[31] = v + even
	a[30] = u + odd
	a[15] = u - odd
	a[14] = v - even
	cosineModulation(&a)
	for i, j := range modulationOrder {
		out[i] = a[j&31]
	}
}

var modulationOrder = [32]uint8{
	0, 1, 16, 17, 8, 9, 24, 25, 4, 5, 20, 21, 12, 13, 28, 29,
	2, 3, 18, 19, 10, 11, 26, 27, 6, 7, 22, 23, 14, 15, 30, 31,
}

func butterfly(a *[32]float32, i, j int, scale float32) {
	x, y := a[i&31], a[j&31]
	a[i&31], a[j&31] = x+y, float32((y-x)*scale)
}

func reflect(a *[32]float32, i, j int) {
	x, y := a[i&31], a[j&31]
	a[i&31], a[j&31] = x+y, x-y
}

// diagonal keeps the factor in float64. Rounding it first would leak energy
// into a quiet side channel.
func diagonal(a *[32]float32, i, j int, scale float64) {
	x, y := a[i&31], a[j&31]
	a[i&31], a[j&31] = x+y, float32(float64(y-x)*scale)
}

// cosineModulation is Tominaga's factored 32-point transform. Its output is
// in the order given by modulationOrder.
func cosineModulation(a *[32]float32) {
	for i := 0; i < 14; i += 2 {
		if i == 6 {
			diagonal(a, 6, 22, math.Sqrt2)
			d := float64(a[23] - a[7])
			a[7] += a[23]
			a[23] = float32(float64(d*math.Sqrt2) - float64(a[7]))
			continue
		}
		scale := windowTaps[13-i][17]
		butterfly(a, i, 28-i, scale)
		butterfly(a, i+1, 29-i, scale)
	}
	a[7] -= a[6]
	a[22] -= a[7]
	a[23] -= a[22]
	reflect(a, 31, 6)
	reflect(a, 30, 7)
	reflect(a, 15, 22)
	reflect(a, 14, 23)

	c3, c11 := windowTaps[3][17], windowTaps[11][17]
	for i := range 2 {
		butterfly(a, 20+i, 24+i, c3)
		butterfly(a, 4+i, 8+i, -c3)
		butterfly(a, i, 12+i, -c11)
		if i == 0 {
			butterfly(a, 16, 28, -c11)
		} else {
			butterfly(a, 17, 29, c11)
		}
		diagonal(a, 2+i, 10+i, -math.Sqrt2)
		diagonal(a, 18+i, 26+i, math.Sqrt2)
		a[26+i] -= a[18+i]
	}
	a[19] -= a[3]
	a[3] -= a[2]
	a[11] -= a[19]
	a[18] -= a[3]
	a[27] -= a[11]
	a[19] -= a[18]
	a[10] -= a[19]
	a[11] -= a[10]
	a[26] -= a[11]
	a[27] -= a[26]
	reflect(a, 31, 2)
	reflect(a, 30, 3)
	reflect(a, 15, 18)
	reflect(a, 14, 19)
	reflect(a, 23, 10)
	reflect(a, 22, 11)
	reflect(a, 7, 26)
	reflect(a, 6, 27)
	diagonal(a, 0, 4, -math.Sqrt2)
	diagonal(a, 1, 5, -math.Sqrt2)
	diagonal(a, 16, 20, -math.Sqrt2)
	diagonal(a, 17, 21, -math.Sqrt2)
	a[28] = -a[28]
	diagonal(a, 8, 12, math.Sqrt2)
	a[12] -= a[8]
	diagonal(a, 9, 13, math.Sqrt2)
	a[13] -= a[9]
	diagonal(a, 24, 28, math.Sqrt2)
	a[28] -= a[24]
	diagonal(a, 25, 29, math.Sqrt2)
	a[29] -= a[25]
	a[24] -= a[16]
	a[20] -= a[24]
	a[28] -= a[20]
	a[25] -= a[17]
	a[21] -= a[25]
	a[29] -= a[21]
	a[17] -= a[1]
	a[9] -= a[17]
	a[25] -= a[9]
	a[5] -= a[25]
	a[21] -= a[5]
	a[13] -= a[21]
	a[29] -= a[13]
	for i := 1; i < 16; i++ {
		a[modulationOrder[i]&31] -= a[modulationOrder[i-1]&31]
	}
	for _, i := range modulationOrder[:16] {
		butterfly(a, int(i), 31-int(i), 1)
	}
}
