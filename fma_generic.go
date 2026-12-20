// SPDX-License-Identifier: LGPL-2.0-or-later

//go:build !arm64 && !amd64.v3 && !(goexperiment.simd && amd64 && go1.27 && !go1.28)

package flame

// fma32 returns x*y + z with a single rounding.
func fma32(x, y, z float32) float32 { return softFMA32(x, y, z) }
