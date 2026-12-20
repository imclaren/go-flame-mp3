// SPDX-License-Identifier: LGPL-2.0-or-later

package flame

// fma32 returns x*y + z with a single rounding. The Go compiler emits one
// fused instruction for this expression on arm64. The conversion of z stops
// the compiler from fusing an earlier product into the sum instead.
// TestFMA32 checks the result against arithmetic of arbitrary precision.
func fma32(x, y, z float32) float32 { return x*y + float32(z) }
