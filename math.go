// SPDX-License-Identifier: LGPL-2.0-or-later
// Go port of Granule, FLAME and LAME, modified 2026-12-20. See NOTICE.md.

package flame

import "math"

// The encoder makes discrete decisions from float32 arithmetic, so the
// rounding of each operation is part of the algorithm. The Go specification
// allows a compiler to fuse a product with a later sum unless the product is
// converted explicitly. Every product in this package that can reach a sum
// is therefore written as float32(x*y) or float64(x*y), and fma32 is the
// only place where a fused operation is intended.

const (
	log10of2  = 0.301029995663981195213738894724493027
	invSqrt2  = 0.707106781186547524400844362104849039
	epsilon64 = 2.220446049250313e-16
)

func abs32(x float32) float32 {
	return math.Float32frombits(math.Float32bits(x) &^ (1 << 31))
}

func sqrt32(x float32) float32 { return float32(math.Sqrt(float64(x))) }

func pow32(x, y float32) float32 { return float32(math.Pow(float64(x), float64(y))) }

func clamp32(x, lo, hi float32) float32 {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func clamp64(x, lo, hi float64) float64 {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

// fastLog2, fastPow and fastExp2 are the polynomial approximations from
// FLAME's flame_quant.h. Other approximations would change close decisions
// near the masking threshold.
func fastLog2(x float32) float32 {
	v := math.Float32bits(x) + 0x004afb0d
	e := int32(v>>23) - 127
	f := math.Float32frombits((v&0x7fffff)+0x3f3504f3) - 1
	f2 := float32(f * f)
	p0 := fma32(f, -0.72120845, 1.4427018)
	p1 := fma32(f, -0.36641327, 0.47979388)
	p2 := fma32(f, -0.20685811, 0.31840712)
	return fma32(f, fma32(f2, fma32(f2, p2, p1), p0), float32(e))
}

func fastPow(x, p float32) float32 {
	if x <= 0 {
		return 0
	}
	return fastExp2(float32(p * fastLog2(x)))
}

func fastExp2(x float32) float32 {
	if x < -126 {
		return 0
	}
	if x > 127 {
		x = 127
	}
	// The rounded addition before the truncation is part of the reference.
	i := uint32(float32(x + 126))
	f := x - (float32(i) - 126)
	f2 := float32(f * f)
	poly := fma32(f2, fma32(f2, 0.01367031, fma32(f, 0.051745, 0.24160436)), fma32(f, 0.6929729, 1.0000035))
	return float32(poly * math.Float32frombits((i+1)<<23))
}

// partitionPoint returns the number of leading indexes for which pred holds.
// It probes the same indexes as the Rust standard library, so that it gives
// the same answer when the sequence is not perfectly ordered.
func partitionPoint(n int, pred func(int) bool) int {
	if n == 0 {
		return 0
	}
	base := 0
	for n > 1 {
		half := n / 2
		if pred(base + half) {
			base += half
		}
		n -= half
	}
	if pred(base) {
		base++
	}
	return base
}

// softFMA32 returns x*y + z with a single rounding on processors without a
// fused instruction. The product of two float32 values is exact in float64,
// so only the sum can round twice. A second rounding matters only when the
// float64 sum lies halfway between two float32 values, or when the result is
// too small for a normal float32.
func softFMA32(x, y, z float32) float32 {
	p := float64(x) * float64(y)
	s := float64(p) + float64(z)
	b := math.Float64bits(s)
	if b&0x1fffffff == 0x10000000 || b&0x7ff0000000000000 < 0x3810000000000000 {
		return roundOdd(float64(p), float64(z), s)
	}
	return float32(s)
}

// roundOdd converts the sum s of p and z to float32. It first moves an
// inexact sum to an odd neighbour, which makes the conversion correct.
func roundOdd(p, z, s float64) float32 {
	t := s - p
	e := (p - (s - t)) + (z - t)
	b := math.Float64bits(s)
	if e != 0 && b&1 == 0 {
		if (e > 0) == (s > 0) {
			b++
		} else {
			b--
		}
	}
	return float32(math.Float64frombits(b))
}
