package main

import (
	"math"
	"testing"
)

// A known ramp with one missing and one rejected sample gives the expected
// counts, mean, sd, extremes and drift; the window is cut to the data.
func TestViewStatistics(test *testing.T) {
	raw := []float64{10, 11, math.NaN(), 13, 14, 500, 16}
	kept := []float64{10, 11, math.NaN(), 13, 14, math.NaN(), 16}
	processed := []float64{10, 11, 12, 13, 14, 15, 16}
	rejected := []bool{false, false, false, false, false, true, false}
	stats := viewStatistics(raw, kept, processed, rejected, 0, 100)

	if stats.Samples != 7 || stats.Missing != 1 || stats.Rejected != 1 || stats.Raw.Count != 5 {
		test.Fatalf("counts: %+v", stats)
	}
	assertClose(test, "rejected %", stats.RejectedPercent(), 100.0/6, 1e-9)
	assertClose(test, "processed mean", stats.Processed.Mean, 13, 1e-9)
	assertClose(test, "processed sd", stats.Processed.Sd, math.Sqrt(28.0/6), 1e-9)
	assertClose(test, "processed sem", stats.Processed.Sem, math.Sqrt(28.0/6)/math.Sqrt(7), 1e-9)
	assertClose(test, "processed min", stats.Processed.Min, 10, 1e-9)
	assertClose(test, "processed max", stats.Processed.Max, 16, 1e-9)
	assertClose(test, "drift per minute", stats.Processed.DriftPerMinute, samplesPerSecond*60, 1e-6)
	assertClose(test, "raw drift per minute", stats.Raw.DriftPerMinute, samplesPerSecond*60, 1e-6)
	if !math.IsNaN(stats.Processed.Noise) || math.IsNaN(stats.Raw.Noise) {
		test.Fatalf("noise: raw %v processed %v", stats.Raw.Noise, stats.Processed.Noise)
	}
}

// An empty window gives no statistics rather than a crash.
func TestViewStatisticsEmpty(test *testing.T) {
	stats := viewStatistics(nil, nil, nil, nil, 0, 0)
	if stats.Samples != 0 || stats.Raw.Count != 0 || !math.IsNaN(stats.Raw.Mean) ||
		!math.IsNaN(stats.RejectedPercent()) {
		test.Fatalf("empty: %+v", stats)
	}
}
