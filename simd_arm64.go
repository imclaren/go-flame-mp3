// SPDX-License-Identifier: LGPL-2.0-or-later

//go:build goexperiment.simd && go1.27 && !go1.28

package flame

import "simd/archsimd"

// vector is constant because every arm64 processor has the instructions.
const vector = true

var codeWeights = [4]int32{-64, -16, -4, -1}

// packCodes returns the magnitudes of four lines, with two bits for each. A
// line has the magnitude two when it is set in both masks.
func packCodes(one, two archsimd.Mask32x4) uint8 {
	// The masks are zero or minus one.
	sum := one.ToInt32x4().Add(two.ToInt32x4())
	return uint8(sum.Mul(archsimd.LoadInt32x4Array(&codeWeights)).ReduceSum())
}

func reverse4(x f32x4) f32x4 {
	v := x.ToBits().ReshapeToUint64s()
	v = v.RotateAllLeft(32)
	return v.InterleaveHi(v.InterleaveLo(v)).ReshapeToUint32s().BitsToFloat32()
}

// fused is fma32 for functions that run only when vector is true.
func fused(x, y, z float32) float32 { return fma32(x, y, z) }
