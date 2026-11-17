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
// 1.4826 x the median |difference| of consecutive kept samples / sqrt(2),
// which a slow drift or a single spike hardly changes.
func assessStability(kept, processed []float64, windowSamples int, k float64) Stability {
	start := len(processed) - windowSamples
	if start < 0 || windowSamples < 3 || len(kept) < len(processed) {
		return Stability{}
	}

	// Least-squares slope of the processed signal against sample index
	var count, sumX, sumY, sumXX, sumXY float64
	for index := start; index < len(processed); index++ {
		value := processed[index]
		if math.IsNaN(value) {
			continue
		}
		x := float64(index - start)
		count++
		sumX, sumY, sumXX, sumXY = sumX+x, sumY+value, sumXX+x*x, sumXY+x*value
	}
	denominator := count*sumXX - sumX*sumX
	if count < float64(windowSamples)/2 || denominator <= 0 {
		return Stability{}
	}
	slope := (count*sumXY - sumX*sumY) / denominator

	// Robust single-sample noise from consecutive differences of kept samples
	differences := make([]float64, 0, windowSamples)
	for index := start + 1; index < len(processed); index++ {
		if !math.IsNaN(kept[index]) && !math.IsNaN(kept[index-1]) {
			differences = append(differences, math.Abs(kept[index]-kept[index-1]))
		}
	}
	if len(differences) < windowSamples/2 {
		return Stability{}
	}
	sort.Float64s(differences)
	noise := 1.4826 * medianOfSorted(differences) / math.Sqrt2

	drift := math.Abs(slope) * float64(windowSamples-1)
	return Stability{Known: true, Stable: drift < k*noise, Drift: drift, Noise: noise}
}
