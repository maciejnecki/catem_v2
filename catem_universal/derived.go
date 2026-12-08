// Naming (renamed in the UI and CSV files on 2026-12-08), not to be mixed up:
//
//   - "Filtered" in the UI and the files (Traces dropdown, stats grid,
//     readout, results table, timed CSV columns mean_filtered_fA and
//     sd_filtered_fA) is the signal after rejection and the filter chain. In
//     the code it is still called "processed": pipelineResult.processed,
//     GraphData.Processed, AppSettings.ShowProcessed (settings key
//     show_processed), colourProcessed, ViewStats.Processed.
//   - "Processed" in the UI (the trace of each sensor under Traces, the
//     Data Processing tab's "Processed trace") is this file's derived trace:
//     rate of change, % change, z-score and so on, of the filtered fA or
//     the S9705's gated Hz. In the code it is called "derived":
//     DerivedSettings, derivedTrace, GraphData.DetectorDerived and
//     S9705Derived, AppSettings.ShowDetectorDerived and ShowS9705Derived.
//
// So "processed" in the code means Filtered on screen, and Processed on
// screen means "derived" in the code. The timed CSV's "processing" column
// (the filter chain's settings) kept its name.

package main

import "math"

// DerivedKind is what a sensor's Processed trace shows of its signal (the
// light detector's filtered fA, the S9705's gated Hz).
type DerivedKind string

// Processed trace kinds.
const (
	DerivedRate          DerivedKind = "rate"
	DerivedSecond        DerivedKind = "second_derivative"
	DerivedPercentChange DerivedKind = "percent_change"
	DerivedLogDifference DerivedKind = "log_difference"
	DerivedPercentStart  DerivedKind = "percent_of_start"
	DerivedRollingSd     DerivedKind = "rolling_sd"
	DerivedZScore        DerivedKind = "z_score"
	DerivedIntegral      DerivedKind = "integral"
)

// derivedKinds are the Processed trace kinds in selector order, with their
// captions.
var derivedKinds = []struct {
	kind    DerivedKind
	caption string
}{
	{DerivedRate, "Rate of change"}, {DerivedSecond, "Second derivative"},
	{DerivedPercentChange, "% change"}, {DerivedLogDifference, "Log difference"},
	{DerivedPercentStart, "% of start (ΔF/F₀)"}, {DerivedRollingSd, "Rolling SD"},
	{DerivedZScore, "Z-score"}, {DerivedIntegral, "Integral"},
}

// RateMethod is how a slope is taken: the difference of neighbouring
// samples, or a least-squares slope over a trailing or a centred window. The
// rolling SD and z-score use its window alignment (trailing or centred).
type RateMethod string

// Slope methods.
const (
	RateDifference RateMethod = "difference"
	RateTrailing   RateMethod = "trailing"
	RateCentred    RateMethod = "centred"
)

// RateUnit is the time unit of the derivatives: per second or per minute.
type RateUnit string

// Derivative time units.
const (
	RatePerSecond RateUnit = "per_second"
	RatePerMinute RateUnit = "per_minute"
)

// DerivedSettings configures the Processed traces: their kind, the slope
// method, the window (the slope's, the lag of % change and log difference,
// the start of % of start, the rolling SD's and z-score's) and the
// derivatives' time unit.
type DerivedSettings struct {
	Kind          DerivedKind `json:"kind"`
	Method        RateMethod  `json:"method"`
	WindowSeconds float64     `json:"window_s"`
	Unit          RateUnit    `json:"unit"`
}

// isDerivative reports whether the kind is a derivative, which uses the
// slope method and the time unit.
func (settings DerivedSettings) isDerivative() bool {
	return settings.Kind == DerivedRate || settings.Kind == DerivedSecond
}

// isRolling reports whether the kind is a rolling statistic, which uses the
// window alignment (trailing or centred).
func (settings DerivedSettings) isRolling() bool {
	return settings.Kind == DerivedRollingSd || settings.Kind == DerivedZScore
}

// usesWindow reports whether the kind uses the window: all but the integral
// and the derivatives by difference.
func (settings DerivedSettings) usesWindow() bool {
	if settings.isDerivative() {
		return settings.Method != RateDifference
	}
	return settings.Kind != DerivedIntegral
}

// unitText is the Processed trace's unit for a sensor measured in
// sensorUnit, whose integral is in integralUnit.
func (settings DerivedSettings) unitText(sensorUnit, integralUnit string) string {
	suffix := "/min"
	if settings.Unit == RatePerSecond {
		suffix = "/s"
	}
	switch settings.Kind {
	case DerivedSecond:
		return sensorUnit + suffix + "²"
	case DerivedPercentChange, DerivedPercentStart:
		return "%"
	case DerivedLogDifference:
		return "ln ratio"
	case DerivedRollingSd:
		return sensorUnit
	case DerivedZScore:
		return "σ"
	case DerivedIntegral:
		return integralUnit
	}
	return sensorUnit + suffix
}

// windowSamples is the window in samples, at least two.
func (settings DerivedSettings) windowSamples() int {
	return max(secondsToSamples(settings.WindowSeconds), 2)
}

// samplesBeforeAndAfter is the window around each sample a slope or rolling
// statistic uses: two samples for the difference, the window ending at the
// sample when trailing, and an odd window centred on it when centred.
func (settings DerivedSettings) samplesBeforeAndAfter() (before, after int) {
	window := settings.windowSamples()
	switch settings.Method {
	case RateDifference:
		if settings.isDerivative() {
			return 1, 0
		}
	case RateCentred:
		half := max(window/2, 1)
		return half, half
	}
	return window - 1, 0
}

// derivedTrace is the Processed trace of values for the settings' kind; NaN
// where a sample is missing or its value is undefined.
func derivedTrace(values []float64, settings DerivedSettings) []float64 {
	window := settings.windowSamples()
	switch settings.Kind {
	case DerivedSecond:
		return rateOfChange(rateOfChange(values, settings), settings)
	case DerivedPercentChange:
		return lagChange(values, window, func(now, before float64) float64 {
			if before <= 0 {
				return math.NaN()
			}
			return 100 * (now - before) / before
		})
	case DerivedLogDifference:
		return lagChange(values, window, func(now, before float64) float64 {
			if before <= 0 || now <= 0 {
				return math.NaN()
			}
			return math.Log(now / before)
		})
	case DerivedPercentStart:
		return percentOfStart(values, window)
	case DerivedRollingSd, DerivedZScore:
		return rollingStatistic(values, settings)
	case DerivedIntegral:
		return integral(values)
	}
	return rateOfChange(values, settings)
}

// rateOfChange is the slope of values at every sample (see slidingSlope), in
// the values' unit per second or per minute.
func rateOfChange(values []float64, settings DerivedSettings) []float64 {
	before, after := settings.samplesBeforeAndAfter()
	scale := float64(samplesPerSecond)
	if settings.Unit != RatePerSecond {
		scale *= 60
	}
	return slidingWindow(values, before, after, func(index int, sums windowSums, reference float64) float64 {
		return sums.slope() * scale
	})
}

// rollingStatistic is, for every sample, the SD of its window's values
// (rolling SD) or how many SDs it lies from their mean (z-score); NaN where
// the sample is missing or fewer than two values fit.
func rollingStatistic(values []float64, settings DerivedSettings) []float64 {
	before, after := settings.samplesBeforeAndAfter()
	return slidingWindow(values, before, after, func(index int, sums windowSums, reference float64) float64 {
		mean, sd := sums.meanAndSd(reference)
		if settings.Kind == DerivedZScore {
			return (values[index] - mean) / sd
		}
		return sd
	})
}

// lagChange is change(now, before) of every sample and the one lag samples
// earlier; NaN where either is missing or there is none that early.
func lagChange(values []float64, lag int, change func(now, before float64) float64) []float64 {
	results := make([]float64, len(values))
	for index, value := range values {
		results[index] = math.NaN()
		if index >= lag && !math.IsNaN(value) && !math.IsNaN(values[index-lag]) {
			results[index] = change(value, values[index-lag])
		}
	}
	return results
}

// percentOfStart is every sample's change from the start in % of it, the
// start being the mean of the first window samples' values; all NaN when the
// start is not above zero.
func percentOfStart(values []float64, window int) []float64 {
	start, _, count := meanAndSd(values[:min(window, len(values))])
	results := make([]float64, len(values))
	for index, value := range values {
		results[index] = math.NaN()
		if count > 0 && start > 0 && !math.IsNaN(value) {
			results[index] = 100 * (value - start) / start
		}
	}
	return results
}

// integral is the running area under values from the start, in the values'
// unit times seconds; missing samples add nothing and have no value.
func integral(values []float64) []float64 {
	results := make([]float64, len(values))
	total := 0.0
	for index, value := range values {
		if math.IsNaN(value) {
			results[index] = math.NaN()
			continue
		}
		total += value / samplesPerSecond
		results[index] = total
	}
	return results
}

// windowSums are the sums over a window's non-NaN values, x being each
// value's offset from the current sample and y the value less a reference.
type windowSums struct {
	count, sumX, sumY, sumXX, sumXY, sumYY float64
}

// slope is the least-squares slope per sample; NaN with fewer than two values.
func (sums windowSums) slope() float64 {
	denominator := sums.count*sums.sumXX - sums.sumX*sums.sumX
	if sums.count < 2 || denominator <= 0 {
		return math.NaN()
	}
	return (sums.count*sums.sumXY - sums.sumX*sums.sumY) / denominator
}

// meanAndSd are the values' mean (reference added back) and sample SD; NaN
// with fewer than two values.
func (sums windowSums) meanAndSd(reference float64) (mean, sd float64) {
	if sums.count < 2 {
		return math.NaN(), math.NaN()
	}
	variance := (sums.sumYY - sums.sumY*sums.sumY/sums.count) / (sums.count - 1)
	return reference + sums.sumY/sums.count, math.Sqrt(math.Max(variance, 0))
}

// slidingWindow is compute's result for every sample from the sums of its
// window, from before samples ahead of it to after samples past it (cut at
// the ends of the series), and the reference its y values are taken from;
// NaN for missing samples, for which compute is not called. The sums are
// shifted by one at each step, so the whole series takes one pass.
func slidingWindow(values []float64, before, after int,
	compute func(index int, sums windowSums, reference float64) float64) []float64 {
	results := make([]float64, len(values))
	var sums windowSums

	// Values are taken relative to the first one present, which leaves
	// slopes and SDs unchanged and keeps the sums small, so less rounding
	// builds up
	reference := 0.0
	for _, value := range values {
		if !math.IsNaN(value) {
			reference = value
			break
		}
	}

	// Adds (sign +1) or removes (sign -1) the value at offset from the sums
	include := func(index, offset int, sign float64) {
		if index < 0 || index >= len(values) || math.IsNaN(values[index]) {
			return
		}
		x, y := float64(offset), values[index]-reference
		sums.count, sums.sumX, sums.sumY = sums.count+sign, sums.sumX+sign*x, sums.sumY+sign*y
		sums.sumXX, sums.sumXY, sums.sumYY = sums.sumXX+sign*x*x, sums.sumXY+sign*x*y, sums.sumYY+sign*y*y
	}

	// The first window, around sample 0
	for offset := -before; offset <= after; offset++ {
		include(offset, offset, 1)
	}
	for index := range values {
		if index > 0 {

			// Moving on one sample shifts every offset down by one, then
			// the newest value enters and the oldest leaves
			sums.sumXY -= sums.sumY
			sums.sumXX += sums.count - 2*sums.sumX
			sums.sumX -= sums.count
			include(index+after, after, 1)
			include(index-before-1, -before-1, -1)
		}

		// An empty window (a gap) drops any rounding left in the value sums
		if sums.count == 0 {
			sums.sumY, sums.sumXY, sums.sumYY = 0, 0, 0
		}
		if math.IsNaN(values[index]) {
			results[index] = math.NaN()
			continue
		}
		results[index] = compute(index, sums, reference)
	}
	return results
}
