// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.
// Adapted from LAME fft.c and fft_pvt.h. NOTICE.md reproduces their notices.
// Copyright 1988, 1993 Ron Mayer.
// Copyright (c) 1999-2000 Takehiro Tominaga.

package flame

import (
	"math"
	"math/bits"
)

// rotation holds the cosine and sine of an angle, then of twice that angle.
type rotation struct{ c, s, cc, ss float32 }

// hartley is a windowed fast Hartley transform of 256 or 1024 points.
type hartley struct {
	window    []float32
	rotations [][]rotation
	data      [2][1024]float32
	bins      [4][513]float32
}

// fusedFrom returns the first rotation that uses the scalar order of the
// reference. The reference computes the earlier ones in vectors of four,
// with a different placement of the fused operations.
func fusedFrom(k int) int { return (k/2-1)/4*4 + 1 }

func newHartley(n int) *hartley {
	h := &hartley{window: make([]float32, n)}
	for i := range h.window {
		x := 2 * math.Pi * (float64(i) + 0.5) / float64(n)
		if n == 1024 {
			h.window[i] = float32(0.42 - float64(0.5*math.Cos(x)) + float64(0.08*math.Cos(2*x)))
		} else {
			h.window[i] = float32(0.5 * (1 - math.Cos(x)))
		}
	}
	for k := 4; k < n; k *= 4 {
		sin, cos := math.Sincos(2 * math.Pi / float64(4*k))
		s, c := float32(sin), float32(cos)
		x, y := c, s
		row := make([]rotation, 0, k/2-1)
		for i := 1; i < k/2; i++ {
			row = append(row, rotation{x, y, fma32(-2*y, y, 1), float32(float32(2*y) * x)})
			if i < fusedFrom(k) {
				x, y = float32(x*c)-float32(y*s), float32(x*s)+float32(y*c)
			} else {
				x, y = fma32(x, c, float32(-y*s)), fma32(y, c, float32(x*s))
			}
		}
		h.rotations = append(h.rotations, row)
	}
	return h
}

// endpoints combines four lines that need no rotation, or a rotation by 45
// degrees when dc is false.
func endpoints(x, y, z, w float32, dc bool) (float32, float32, float32, float32) {
	u, v := x+y, x-y
	var p, q float32
	if dc {
		p, q = z+w, z-w
	} else {
		p = float32(float64(z) * math.Sqrt2)
		q = float32(float64(w) * math.Sqrt2)
	}
	return u + p, v + q, u - p, v - q
}

// quad holds one line and its reflection from each of four groups.
type quad struct{ x0, x1, y0, y1, z0, z1, w0, w1 float32 }

// rotateScalar follows the operation order of the scalar reference code.
func (v *quad) rotateScalar(r *rotation) {
	a := fma32(r.ss, v.y1, float32(r.cc*v.y0))
	b := fma32(r.ss, v.y0, float32(-r.cc*v.y1))
	f0, f1 := v.x0+a, v.x0-a
	g0, g1 := v.x1+b, v.x1-b
	a = fma32(r.ss, v.w1, float32(r.cc*v.w0))
	b = fma32(r.ss, v.w0, float32(-r.cc*v.w1))
	f2, f3 := v.z0+a, v.z0-a
	g2, g3 := v.z1+b, v.z1-b
	a = fma32(r.c, f2, float32(r.s*g3))
	b = fma32(r.s, f2, float32(-r.c*g3))
	p := fma32(r.s, g2, float32(r.c*f3))
	q := fma32(r.c, g2, float32(-r.s*f3))
	v.x0, v.x1 = f0+a, g0+p
	v.y0, v.y1 = f1+q, g1+b
	v.z0, v.z1 = f0-a, g0-p
	v.w0, v.w1 = f1-q, g1-b
}

// stage combines groups of k lines into groups of 4k.
func stage(data []float32, k int, row []rotation) {
	fused := fusedFrom(k)
	for ; len(data) >= 4*k; data = data[4*k:] {
		x, y, z, w := data[:k], data[k:2*k], data[2*k:3*k], data[3*k:4*k]
		x[0], y[0], z[0], w[0] = endpoints(x[0], y[0], z[0], w[0], true)
		m := k / 2
		x[m], y[m], z[m], w[m] = endpoints(x[m], y[m], z[m], w[m], false)
		for i := 1; i < fused; i++ {
			j := k - i
			r := &row[i-1]
			x0, x1, y0, y1 := x[i], x[j], y[i], y[j]
			z0, z1, w0, w1 := z[i], z[j], w[i], w[j]
			a := fma32(r.ss, y1, float32(r.cc*y0))
			b := fma32(-r.cc, y1, float32(r.ss*y0))
			f0, f1 := x0+a, x0-a
			g0, g1 := x1+b, x1-b
			a = fma32(r.ss, w1, float32(r.cc*w0))
			b = fma32(-r.cc, w1, float32(r.ss*w0))
			f2, f3 := z0+a, z0-a
			g2, g3 := z1+b, z1-b
			a = fma32(r.s, g3, float32(r.c*f2))
			b = fma32(-r.c, g3, float32(r.s*f2))
			x[i], z[i] = f0+a, f0-a
			y[j], w[j] = g1+b, g1-b
			a = fma32(r.c, f3, float32(r.s*g2))
			b = fma32(-r.s, f3, float32(r.c*g2))
			x[j], z[j] = g0+a, g0-a
			y[i], w[i] = f1+b, f1-b
		}
		for i := fused; i < k/2; i++ {
			j := k - i
			v := quad{x[i], x[j], y[i], y[j], z[i], z[j], w[i], w[j]}
			v.rotateScalar(&row[i-1])
			x[i], x[j], y[i], y[j] = v.x0, v.x1, v.y0, v.y1
			z[i], z[j], w[i], w[j] = v.z0, v.z1, v.w0, v.w1
		}
	}
}

func (h *hartley) transform(samples, data []float32) {
	n := len(h.window)
	samples, window := samples[:n], h.window[:n]
	groups := n / 16
	blocks := groups / 4
	shift := bits.UintSize - bits.TrailingZeros(uint(blocks))
	reversed := [4]int{0, 2, 1, 3}
	for i := range blocks {
		base := 4 * int(bits.Reverse(uint(i))>>shift)
		for k := range 4 {
			v := (*[16]float32)(data[16*(i+reversed[k]*blocks):])
			for g, q := range reversed {
				p := base + q*groups + k
				a := float32(samples[p] * window[p])
				b := float32(samples[p+n/2] * window[p+n/2])
				c := float32(samples[p+n/4] * window[p+n/4])
				d := float32(samples[p+3*n/4] * window[p+3*n/4])
				v[4*g] = (a + b) + (c + d)
				v[4*g+1] = (a - b) + (c - d)
				v[4*g+2] = (a + b) - (c + d)
				v[4*g+3] = (a - b) - (c - d)
			}
			v[0], v[4], v[8], v[12] = endpoints(v[0], v[4], v[8], v[12], true)
			v[2], v[6], v[10], v[14] = endpoints(v[2], v[6], v[10], v[14], false)
			r := quad{v[1], v[3], v[5], v[7], v[9], v[11], v[13], v[15]}
			r.rotateScalar(&h.rotations[0][0])
			v[1], v[3], v[5], v[7] = r.x0, r.x1, r.y0, r.y1
			v[9], v[11], v[13], v[15] = r.z0, r.z1, r.w0, r.w1
		}
	}
	k := 16
	for _, row := range h.rotations[1:] {
		stage(data[:n], k, row)
		k *= 4
	}
}

// energy returns the power spectra of the windows that begin at start. Mono
// input gives one spectrum. Stereo input gives left, right, mid and side.
// The result is valid until the next call.
func (h *hartley) energy(pcm [][1024]float32, start int) [][513]float32 {
	n := len(h.window)
	half := n / 2
	for ch := range pcm {
		h.transform(pcm[ch][start:], h.data[ch][:])
	}
	power := func(a, b float32) float32 { return float32(fma32(b, b, float32(a*a)) * 0.5) }
	l, r := &h.data[0], &h.data[1]
	left, right, mid, side := &h.bins[0], &h.bins[1], &h.bins[2], &h.bins[3]
	if len(pcm) == 1 {
		left[0] = float32(l[0] * l[0])
		left[half] = float32(l[half] * l[half])
		for i := 1; i < half; i++ {
			left[i] = power(l[i], l[n-i])
		}
		return h.bins[:1]
	}
	for _, i := range [2]int{0, half} {
		m := float32((l[i] + r[i]) * invSqrt2)
		s := float32((l[i] - r[i]) * invSqrt2)
		left[i], right[i] = float32(l[i]*l[i]), float32(r[i]*r[i])
		mid[i], side[i] = float32(m*m), float32(s*s)
	}
	for i := 1; i < half; i++ {
		a, b, c, d := l[i&1023], r[i&1023], l[(n-i)&1023], r[(n-i)&1023]
		left[i], right[i] = power(a, c), power(b, d)
		mid[i] = power(float32((a+b)*invSqrt2), float32((c+d)*invSqrt2))
		side[i] = power(float32((a-b)*invSqrt2), float32((c-d)*invSqrt2))
	}
	return h.bins[:]
}
