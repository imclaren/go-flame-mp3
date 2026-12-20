// SPDX-License-Identifier: LGPL-2.0-or-later

//go:build !(goexperiment.simd && (amd64 || arm64) && go1.27 && !go1.28)

package flame

func addMin(dst, src []float32, cost float32) { addMinGo(dst, src, cost) }
func addRow(dst, src []float32)               { addRowGo(dst, src) }
func addPairMin(dst, a, b []float32)          { addPairMinGo(dst, a, b) }
func pairMin(dst, a, b []float32)             { pairMinGo(dst, a, b) }

func batchBand(p *batchPrices, c *candidates, capped bool, out *batchTotals) {
	batchBandGo(p, c, capped, out)
}

func scoreGroups(powers, mag []float32, p *smallParams, codes *smallCodes, sums *[2][4]float32) {
	scoreGroupsGo(powers, mag, p, codes, sums)
}

func scoreLargeGroups(powers, mag []float32, step, inv float32, book *packedBook, out *largeSums) {
	scoreLargeGroupsGo(powers, mag, step, inv, book, out)
}

func windowSums(x *[512]float32, s, t *[16]float32) { windowSumsGo(x, s, t) }

func priceCandidates(c *candidates, lp, delta, none float32, costs []float32) {
	priceCandidatesGo(c, lp, delta, none, costs)
}

func combineCosts(a, b, c *[longLanes]float32, penalty float32, costs, best *[longLanes]float32) {
	combineCostsGo(a, b, c, penalty, costs, best)
}

func measureCandidates(p *quantProfile, m *bandMetric, noise, energy []float32) {
	measureCandidatesGo(p, m, noise, energy)
}

func spreadMaskers(weights []float32, m []maskers, self, channels int, radius *[4]int32, out *maskers) {
	spreadMaskersGo(weights, m, self, channels, radius, out)
}
