package main

import (
	"math"
	"math/rand"
	"testing"
)

// noisySeries is level + slope per sample + Gaussian noise of the given sd.
func noisySeries(length int, level, slope, sd float64, seed int64) []float64 {
	random := rand.New(rand.NewSource(seed))
	series := make([]float64, length)
	for index := range series {
		series[index] = level + slope*float64(index) + sd*random.NormFloat64()
	}
	return series
}

// A flat noisy signal is stable; its noise estimate is close to the true sd.
func TestStabilityFlat(test *testing.T) {
	raw := noisySeries(1000, 12000, 0, 4, 1)
	processed := movingMean(raw, 21, AlignCentred)
	stability := assessStability(raw, processed, 400, 1)
	if !stability.Known || !stability.Stable {
		test.Fatalf("flat signal not stable: %+v", stability)
	}
	assertClose(test, "noise sd", stability.Noise, 4, 0.6)
}

// A drift of 10 noise sd across the window is not stable, and the drift is measured.
func TestStabilityDrift(test *testing.T) {
	raw := noisySeries(1000, 12000, 40.0/399, 4, 2)
	processed := movingMean(raw, 21, AlignCentred)
	stability := assessStability(raw, processed, 400, 1)
	if !stability.Known || stability.Stable {
		test.Fatalf("drifting signal reported stable: %+v", stability)
	}
	assertClose(test, "drift", stability.Drift, 40, 4)
}

// Spikes and a few missing samples barely change the noise estimate.
func TestStabilityRobust(test *testing.T) {
	raw := noisySeries(1000, 12000, 0, 4, 3)
	for index := 610; index < 1000; index += 37 {
		raw[index] += 500
	}
	raw[700] = math.NaN()
	stability := assessStability(raw, raw, 400, 1)
	assertClose(test, "noise sd with spikes", stability.Noise, 4, 0.8)
}

// Less than one window of data is not judged.
func TestStabilityNeedsFullWindow(test *testing.T) {
	raw := noisySeries(300, 12000, 0, 4, 4)
	if stability := assessStability(raw, raw, 400, 1); stability.Known {
		test.Fatalf("judged with too little data: %+v", stability)
	}
}
