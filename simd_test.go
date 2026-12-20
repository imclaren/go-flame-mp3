// SPDX-License-Identifier: LGPL-2.0-or-later

package flame

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// TestKernels compares the versions that use the simd package with the
// ordinary versions. Without the experiment, both are the same code.
func TestKernels(t *testing.T) {
	initTables.Do(buildTables)
	r := rand.New(rand.NewPCG(1, 2))
	// values returns numbers over many orders of magnitude, and some zeros.
	values := func(n int, low, high float64) []float32 {
		out := make([]float32, n)
		for i := range out {
			if r.IntN(16) != 0 {
				out[i] = float32(math.Pow(10, low+(high-low)*r.Float64()))
			}
		}
		return out
	}
	check := func(name string, ok bool) {
		t.Helper()
		if !ok {
			t.Fatalf("The two versions of %s differ.", name)
		}
	}
	for round := range 20000 {
		n := r.IntN(80)
		a, b, dst := values(n, -3, 3), values(n, -3, 3), values(n, -3, 3)
		want := slices.Clone(dst)
		cost := values(1, -3, 3)[0]
		addMin(dst, a, cost)
		addMinGo(want, a, cost)
		check("addMin", slices.Equal(dst, want))
		addRow(dst, a)
		addRowGo(want, a)
		check("addRow", slices.Equal(dst, want))
		addPairMin(dst, a, b)
		addPairMinGo(want, a, b)
		check("addPairMin", slices.Equal(dst, want))
		pairMin(dst, a, b)
		pairMinGo(want, a, b)
		check("pairMin", slices.Equal(dst, want))

		// Candidates and their prices.
		count := 1 + r.IntN(40)
		noise, energy := values(count, -6, 6), values(count, -6, 6)
		var c candidates
		for i := range count {
			c.add(noise[i], energy[i], uint16(r.Uint32()), selection{})
		}
		var prices batchPrices
		for i := range batchLanes {
			v := values(3, -4, 1)
			prices.lambda[i], prices.lp[i], prices.delta[i] = v[0], v[1], v[2]
		}
		var got, expected batchTotals
		capped := round%2 == 0
		batchBand(&prices, &c, capped, &got)
		batchBandGo(&prices, &c, capped, &expected)
		check("batchBand", got == expected)
		x, y := make([]float32, count), make([]float32, count)
		none := values(1, -2, 6)[0]
		priceCandidates(&c, cost, prices.delta[0], none, x)
		priceCandidatesGo(&c, cost, prices.delta[0], none, y)
		check("priceCandidates", slices.Equal(x, y))

		// The distortion measures for every profile.
		rate := bitrates[round%10]
		config, err := NewConfig(44100, Mono, rate)
		if err != nil {
			t.Fatal(err)
		}
		p := newQuantProfile(config)
		p.side = r.IntN(4) == 0
		v := values(4, -5, 5)
		m := bandMetric{energy: v[0] + 1e-6, invMask: v[1], weight: v[2]}
		m.amplitude, m.floor = sqrt32(m.energy), float32(m.energy*p.floor)
		if r.IntN(2) == 0 {
			m.penalty = v[3]
		}
		if r.IntN(2) == 0 {
			m.blend = r.Float32()
		}
		for i := range energy {
			// Most energies lie near that of the band.
			if i%3 != 0 {
				energy[i] = float32(m.energy * float32(1.3*r.Float32()))
			}
		}
		noiseGo, energyGo := slices.Clone(noise), slices.Clone(energy)
		measureCandidates(&p, &m, noise, energy)
		measureCandidatesGo(&p, &m, noiseGo, energyGo)
		check("measureCandidates", slices.Equal(noise, noiseGo) && slices.Equal(energy, energyGo))

		// The kernels that quantize a band.
		lines := 4 * (1 + r.IntN(maxBandLines/4))
		mag := values(lines, -2, 3)
		powers := make([]float32, lines)
		var peak float32
		for i, v := range mag {
			powers[i] = sqrt32(float32(v * sqrt32(v)))
			peak = max(peak, powers[i])
		}
		limits := roundLimits[round%2]
		small := smallParams{limits[1] * 1.2 / max(peak, 1e-3), limits[0], limits[1], cost, float32(pow43[2] * cost)}
		var codes, codesGo smallCodes
		var sums, sumsGo [2][4]float32
		scoreGroups(powers, mag, &small, &codes, &sums)
		scoreGroupsGo(powers, mag, &small, &codesGo, &sumsGo)
		check("scoreGroups", codes == codesGo && sums == sumsGo)
		inv := float32(math.Pow(10, 3.9*r.Float64())) / max(peak, 1e-3)
		var large, largeGo largeSums
		book := &families[1+r.IntN(7)]
		scoreLargeGroups(powers, mag, cost, inv, book, &large)
		scoreLargeGroupsGo(powers, mag, cost, inv, book, &largeGo)
		check("scoreLargeGroups", large == largeGo)

		// The filterbank and the masking model.
		var window [512]float32
		for i := range window {
			window[i] = float32(r.NormFloat64() * 10000)
		}
		var s0, t0, s1, t1 [16]float32
		windowSums(&window, &s0, &t0)
		windowSumsGo(&window, &s1, &t1)
		check("windowSums", [15]float32(s0[:]) == [15]float32(s1[:]) && [15]float32(t0[:]) == [15]float32(t1[:]))
		size := 1 + r.IntN(40)
		weights, data := values(size, -3, 0), values(4*size, 0, 4)
		spectrum := make([]maskers, size)
		for i := range spectrum {
			spectrum[i] = maskers(data[4*i:])
			weights[i] += 1e-6
		}
		radius := [4]int32{int32(r.IntN(4) - 1), int32(r.IntN(4) - 1), int32(r.IntN(4) - 1), 2}
		self, channels := r.IntN(size), 1+3*r.IntN(2)
		var sum, sumGo maskers
		spreadMaskers(weights, spectrum, self, channels, &radius, &sum)
		spreadMaskersGo(weights, spectrum, self, channels, &radius, &sumGo)
		check("spreadMaskers", slices.Equal(sum[:channels], sumGo[:channels]))

		var e [5][longLanes]float32
		for i := range e {
			copy(e[i][:], values(longLanes, -3, 3))
		}
		best := e[4]
		combineCosts(&e[0], &e[1], &e[2], cost, &e[3], &e[4])
		lanes := e[3]
		combineCostsGo(&e[0], &e[1], &e[2], cost, &lanes, &best)
		check("combineCosts", lanes == e[3] && best == e[4])
	}
}
