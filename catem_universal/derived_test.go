package main

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
)

// rampValues is a straight line rising by step per sample.
func rampValues(count int, step float64) []float64 {
	values := make([]float64, count)
	for index := range values {
		values[index] = 1000 + step*float64(index)
	}
	return values
}

// noisyValues is a slow ramp with noise and 5 % of samples missing.
func noisyValues(count int) []float64 {
	generator := rand.New(rand.NewSource(1))
	values := make([]float64, count)
	for index := range values {
		values[index] = 5000 + 0.01*float64(index) + generator.NormFloat64()*3
		if generator.Float64() < 0.05 {
			values[index] = math.NaN()
		}
	}
	return values
}

// Every slope method gives a ramp's exact rate at every sample, ends included.
func TestRateOfRamp(test *testing.T) {
	values := rampValues(400, 0.5)
	for _, method := range []RateMethod{RateDifference, RateTrailing, RateCentred} {
		rates := derivedTrace(values, DerivedSettings{Kind: DerivedRate, Method: method, WindowSeconds: 2,
			Unit: RatePerSecond})
		for index := 1; index < len(values); index++ {
			assertClose(test, fmt.Sprintf("%s at %d", method, index), rates[index], 0.5*samplesPerSecond, 1e-6)
		}
	}
}

// The unit scales the slope per sample to per second or per minute.
func TestRateUnits(test *testing.T) {
	values := rampValues(100, 2)
	perSecond := rateOfChange(values, DerivedSettings{Method: RateTrailing, WindowSeconds: 1, Unit: RatePerSecond})
	perMinute := rateOfChange(values, DerivedSettings{Method: RateTrailing, WindowSeconds: 1, Unit: RatePerMinute})
	assertClose(test, "per second", perSecond[50], 2*samplesPerSecond, 1e-6)
	assertClose(test, "per minute", perMinute[50], 2*samplesPerSecond*60, 1e-6)
}

// A missing sample has no rate, a window with fewer than two values has none,
// and the rate is right again after a gap longer than the window.
func TestRateAcrossGaps(test *testing.T) {
	values := rampValues(200, 1)
	for index := 50; index < 120; index++ {
		values[index] = math.NaN()
	}
	rates := rateOfChange(values, DerivedSettings{Method: RateTrailing, WindowSeconds: 1, Unit: RatePerSecond})
	assertClose(test, "first sample", rates[0], math.NaN(), 0)
	assertClose(test, "missing sample", rates[80], math.NaN(), 0)
	assertClose(test, "one value after the gap", rates[120], math.NaN(), 0)
	assertClose(test, "after the gap", rates[150], samplesPerSecond, 1e-6)
}

// The sliding sums match a straight-line fit and a mean / SD over each
// window on noisy data with gaps, for trailing, centred and two-sample
// windows.
func TestSlidingWindowMatchesDirectSums(test *testing.T) {
	values := noisyValues(3000)
	for _, window := range []struct{ before, after int }{{199, 0}, {100, 100}, {1, 0}} {
		slopes := slidingWindow(values, window.before, window.after,
			func(index int, sums windowSums, reference float64) float64 { return sums.slope() })
		sds := slidingWindow(values, window.before, window.after,
			func(index int, sums windowSums, reference float64) float64 {
				_, sd := sums.meanAndSd(reference)
				return sd
			})
		for index := range values {
			from, to := max(index-window.before, 0), min(index+window.after+1, len(values))
			wantSlope, _ := lineSlope(values, from, to)
			_, wantSd, count := meanAndSd(values[from:to])
			if math.IsNaN(values[index]) {
				wantSlope, wantSd = math.NaN(), math.NaN()
			}
			if count < 2 {
				wantSd = math.NaN()
			}
			label := fmt.Sprintf("window %v at %d", window, index)
			assertClose(test, label+" slope", slopes[index], wantSlope, 1e-9)
			assertClose(test, label+" sd", sds[index], wantSd, 1e-7)
		}
	}
}

// The second derivative of a parabola a·t² is 2a, in the unit squared.
func TestSecondDerivative(test *testing.T) {
	values := make([]float64, 600)
	for index := range values {
		seconds := float64(index) / samplesPerSecond
		values[index] = 3 * seconds * seconds
	}
	second := derivedTrace(values, DerivedSettings{Kind: DerivedSecond, Method: RateCentred, WindowSeconds: 1,
		Unit: RatePerSecond})
	assertClose(test, "per second²", second[300], 6, 1e-6)
	perMinute := derivedTrace(values, DerivedSettings{Kind: DerivedSecond, Method: RateCentred, WindowSeconds: 1,
		Unit: RatePerMinute})
	assertClose(test, "per minute²", perMinute[300], 6*3600, 1e-3)
}

// % change and log difference compare each sample with the one a lag
// earlier, blank where there is none or a value is not above zero.
func TestLagChanges(test *testing.T) {
	values := []float64{100, 50, 110, 0, 121, -5, 133.1}
	settings := DerivedSettings{WindowSeconds: 2.0 / samplesPerSecond}
	settings.Kind = DerivedPercentChange
	percent := derivedTrace(values, settings)
	settings.Kind = DerivedLogDifference
	logs := derivedTrace(values, settings)
	assertClose(test, "% before the lag", percent[1], math.NaN(), 0)
	assertClose(test, "% change", percent[2], 10, 1e-9)
	assertClose(test, "% from zero", percent[5], math.NaN(), 0)
	assertClose(test, "% change later", percent[6], 10, 1e-9)
	assertClose(test, "log difference", logs[4], math.Log(1.1), 1e-12)
	assertClose(test, "log of zero", logs[3], math.NaN(), 0)
}

// % of start is the change from the first window's mean; nothing without a
// start above zero.
func TestPercentOfStart(test *testing.T) {
	values := []float64{90, 110, 150, math.NaN(), 50}
	settings := DerivedSettings{Kind: DerivedPercentStart, WindowSeconds: 2.0 / samplesPerSecond}
	percent := derivedTrace(values, settings)
	assertClose(test, "at the start", percent[0], -10, 1e-9)
	assertClose(test, "later", percent[2], 50, 1e-9)
	assertClose(test, "missing", percent[3], math.NaN(), 0)
	negative := derivedTrace([]float64{-1, -1, 5}, settings)
	assertClose(test, "start below zero", negative[2], math.NaN(), 0)
}

// The z-score is how many window SDs a sample lies from the window mean.
func TestZScore(test *testing.T) {
	values := []float64{1, 2, 3, 4, 10}
	settings := DerivedSettings{Kind: DerivedZScore, Method: RateTrailing, WindowSeconds: 5.0 / samplesPerSecond}
	scores := derivedTrace(values, settings)
	mean, sd, _ := meanAndSd(values)
	assertClose(test, "last sample", scores[4], (10-mean)/sd, 1e-9)
	assertClose(test, "first sample", scores[0], math.NaN(), 0)
}

// The integral adds each value times the sample time; a missing sample adds
// nothing and has no value.
func TestIntegral(test *testing.T) {
	values := []float64{20, 20, math.NaN(), 40}
	area := derivedTrace(values, DerivedSettings{Kind: DerivedIntegral})
	assertClose(test, "after two", area[1], 2, 1e-12)
	assertClose(test, "missing", area[2], math.NaN(), 0)
	assertClose(test, "after the gap", area[3], 4, 1e-12)
}

// Each kind's unit follows the sensor's unit and the time unit.
func TestDerivedUnits(test *testing.T) {
	cases := map[DerivedKind]string{DerivedRate: "fA/min", DerivedSecond: "fA/min²", DerivedPercentChange: "%",
		DerivedRollingSd: "fA", DerivedZScore: "σ", DerivedIntegral: "fC"}
	for kind, want := range cases {
		got := DerivedSettings{Kind: kind, Unit: RatePerMinute}.unitText("fA", "fC")
		if got != want {
			test.Errorf("%s: %q, want %q", kind, got, want)
		}
	}
}
