// SPDX-License-Identifier: LGPL-2.0-or-later

//go:build goexperiment.simd && go1.27 && !go1.28

package flame

import "simd/archsimd"

// vector reports whether the processor has the instructions that the vector
// code uses. Processors without them run the ordinary code.
var vector = archsimd.X86.AVX2() && archsimd.X86.FMA()

// spreadBits moves bit i of a mask to the position of line i in a code. The
// first line has the highest position.
var spreadBits = func() (out [16]uint8) {
	for i := range out {
		for lane := range 4 {
			if i>>lane&1 != 0 {
				out[i] |= 64 >> (2 * lane)
			}
		}
	}
	return out
}()

// packCodes returns the magnitudes of four lines, with two bits for each. A
// line has the magnitude two when it is set in both masks.
func packCodes(one, two archsimd.Mask32x4) uint8 {
	return spreadBits[one.ToBits()&15] + spreadBits[two.ToBits()&15]
}

func reverse4(x f32x4) f32x4 {
	return x.ToBits().PermuteScalars(3, 2, 1, 0).BitsToFloat32()
}

// fused is fma32 for functions that run only when vector is true. It has no
// alternative for other processors, so the compiler can inline it.
func fused(x, y, z float32) float32 {
	return splat(x).MulAdd(splat(y), splat(z)).GetElem(0)
}
