// SPDX-License-Identifier: LGPL-2.0-or-later

//go:build !arm64

package flame

// fma32 returns x*y + z with a single rounding.
func fma32(x, y, z float32) float32 { return softFMA32(x, y, z) }
