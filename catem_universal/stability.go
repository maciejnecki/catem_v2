package main

import (
	"math"
	"sort"
)

// Stability says whether the newest stretch of the signal is steady enough to
// measure. Drift is the change of a straight line fitted to the processed
// signal across the window; Noise is the robust sd of one kept raw sample.
// Known is false until a full window with enough samples exists.
type Stability struct {
	Known  bool
	Stable bool
	Drift  float64
	Noise  float64
}

// DriftInNoise is the drift as a multiple of the noise sd.
func (stability Stability) DriftInNoise() float64 {
	if stability.Noise <= 0 {
		return math.Inf(1)
	}
	return stability.Drift / stability.Noise
}

// assessStability judges the last windowSamples samples: stable when the
// fitted drift across the window is below k x the noise sd. The noise sd is
// the robustNoise of the kept samples, which a slow drift or a single spike
// hardly changes.
func assessStability(kept, processed []float64, windowSamples int, k float64) Stability {
	start := len(processed) - windowSamples
	if start < 0 || windowSamples < 3 || len(kept) < len(processed) {
		return Stability{}
	}
	slope, count := lineSlope(processed, start, len(processed))
	if float64(count) < float64(windowSamples)/2 || math.IsNaN(slope) {
		return Stability{}
	}
	noise, differences := robustNoise(kept, start, len(processed))
	if differences < windowSamples/2 {
		return Stability{}
	}
	drift := math.Abs(slope) * float64(windowSamples-1)
	return Stability{Known: true, Stable: drift < k*noise, Drift: drift, Noise: noise}
}

// lineSlope is the least-squares slope per sample of the non-NaN values in
// [start, end) against their index, with how many values it used; NaN when
// fewer than two distinct indices have values.
func lineSlope(values []float64, start, end int) (slope float64, count int) {
	var sumX, sumY, sumXX, sumXY float64
	for index := start; index < end; index++ {
		value := values[index]
		if math.IsNaN(value) {
			continue
		}
		x := float64(index - start)
		count++
		sumX, sumY, sumXX, sumXY = sumX+x, sumY+value, sumXX+x*x, sumXY+x*value
	}
	denominator := float64(count)*sumXX - sumX*sumX
	if denominator <= 0 {
		return math.NaN(), count
	}
	return (float64(count)*sumXY - sumX*sumY) / denominator, count
}

// robustNoise is the sd of one sample estimated from consecutive differences
// of the non-NaN values in [start, end): 1.4826 x the median |difference| /
// sqrt(2), with how many differences it used; NaN when there are none.
func robustNoise(values []float64, start, end int) (noise float64, count int) {
	differences := make([]float64, 0, max(0, end-start))
	for index := start + 1; index < end; index++ {
		if !math.IsNaN(values[index]) && !math.IsNaN(values[index-1]) {
			differences = append(differences, math.Abs(values[index]-values[index-1]))
		}
	}
	sort.Float64s(differences)
	return 1.4826 * medianOfSorted(differences) / math.Sqrt2, len(differences)
}
