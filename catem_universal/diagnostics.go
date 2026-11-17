package main

import (
	"fmt"
	"math"
	"sort"
)

// Diagnostics describes how the processing chain performs on one stretch of
// data (the window visible on the graph) and what to change.
//
// Allan deviation: for each averaging time tau, the typical change between
// neighbouring tau-long means (overlapping estimator). White noise falls as
// 1/sqrt(tau); where drift takes over the curve flattens and rises, so its
// minimum is the most useful averaging time.
type Diagnostics struct {
	Known               bool
	WindowSeconds       float64
	Taus                []float64
	AllanKept           []float64
	AllanProcessed      []float64
	BestTau             float64
	BestAllan           float64
	AllanStillFalling   bool
	SampleNoise         float64
	NoiseReduction      float64
	RiseTime            float64
	Overshoot           float64
	Delay               float64
	ResidualCorrelation float64
	NoiseCorrelation    float64
	RejectedShare       float64
	ExpectedShare       float64
	Advice              []string
	Warnings            []string
}

// Advice thresholds: a residual lag-1 correlation this much above the raw
// noise's own lag-1 correlation means the filters remove real signal (the
// board's noise is itself correlated, so what any filter removes inherits
// that); a noise reduction below this means they hardly
// smooth; a rejection share above this many times the Gaussian expectation
// (and above the floor) means real spikes or too tight a rule.
const (
	adviceResidualExcess     = 0.3
	noiseCorrelationSpikeK   = 6
	adviceNoiseReduction     = 1.5
	adviceRejectionFactor    = 10
	adviceRejectionFloor     = 0.005
	minimumDiagnosticSamples = 10 * samplesPerSecond
)

// computeDiagnostics analyses samples first .. last-1.
func computeDiagnostics(raw []float64, result pipelineResult, first, last int, settings ProcessingSettings,
	timedSeconds float64) Diagnostics {
	first, last = max(first, 0), min(last, len(result.processed))
	if last-first < minimumDiagnosticSamples || len(result.kept) < last {
		return Diagnostics{}
	}
	kept := fillGaps(result.kept[first:last])
	processed := fillGaps(result.processed[first:last])
	if kept == nil || processed == nil {
		return Diagnostics{}
	}
	diagnostics := Diagnostics{Known: true, WindowSeconds: float64(last-first) / samplesPerSecond}

	// Allan deviation of the kept raw and the processed signal
	averagingSamples := allanAveragingSamples(len(kept))
	diagnostics.AllanKept = allanDeviation(kept, averagingSamples)
	diagnostics.AllanProcessed = allanDeviation(processed, averagingSamples)
	best := 0
	for index, samples := range averagingSamples {
		diagnostics.Taus = append(diagnostics.Taus, float64(samples)/samplesPerSecond)
		if diagnostics.AllanKept[index] < diagnostics.AllanKept[best] {
			best = index
		}
	}
	diagnostics.BestTau, diagnostics.BestAllan = diagnostics.Taus[best], diagnostics.AllanKept[best]
	diagnostics.AllanStillFalling = !risesAfter(diagnostics.AllanKept, averagingSamples, best, len(kept))
	diagnostics.SampleNoise = diagnostics.AllanKept[0]
	if diagnostics.AllanProcessed[0] > 0 {
		diagnostics.NoiseReduction = diagnostics.AllanKept[0] / diagnostics.AllanProcessed[0]
	}

	diagnostics.RiseTime, diagnostics.Overshoot, diagnostics.Delay = stepResponse(settings)
	diagnostics.ResidualCorrelation = residualCorrelation(result.kept[first:last], result.processed[first:last])
	diagnostics.NoiseCorrelation = noiseCorrelation(result.kept[first:last])

	// Share of received samples rejected, and what Gaussian noise alone would give
	received, rejected := 0, 0
	for index := first; index < last; index++ {
		if !math.IsNaN(raw[index]) {
			received++
		}
		if result.rejected[index] {
			rejected++
		}
	}
	if received > 0 {
		diagnostics.RejectedShare = float64(rejected) / float64(received)
	}
	diagnostics.ExpectedShare = math.NaN()
	if settings.Rejection.Mode == RejectNoise {
		diagnostics.ExpectedShare = math.Erfc(settings.Rejection.NoiseK / math.Sqrt2)
	}
	diagnostics.Advice, diagnostics.Warnings = diagnostics.advise(timedSeconds)
	return diagnostics
}

// fillGaps returns a copy with missing samples filled by straight lines
// between their neighbours (ends: the nearest sample); nil if all missing.
func fillGaps(values []float64) []float64 {
	filled := make([]float64, len(values))
	copy(filled, values)
	previous := -1
	for index, value := range filled {
		if math.IsNaN(value) {
			continue
		}
		if previous < 0 {
			for gap := 0; gap < index; gap++ {
				filled[gap] = value
			}
		} else {
			for gap := previous + 1; gap < index; gap++ {
				fraction := float64(gap-previous) / float64(index-previous)
				filled[gap] = filled[previous] + fraction*(value-filled[previous])
			}
		}
		previous = index
	}
	if previous < 0 {
		return nil
	}
	for gap := previous + 1; gap < len(filled); gap++ {
		filled[gap] = filled[previous]
	}
	return filled
}

// allanAveragingSamples are the averaging lengths in samples: 1 and then
// steps of about 26 % (10 per decade) up to a quarter of the data.
func allanAveragingSamples(length int) []int {
	var lengths []int
	for samples := 1.0; int(samples) <= length/4; samples *= 1.2589 {
		if count := int(samples); len(lengths) == 0 || count > lengths[len(lengths)-1] {
			lengths = append(lengths, count)
		}
	}
	return lengths
}

// allanDeviation is the overlapping Allan deviation of values for each
// averaging length, using running sums so each length costs one pass.
func allanDeviation(values []float64, averagingSamples []int) []float64 {
	sums := make([]float64, len(values)+1)
	for index, value := range values {
		sums[index+1] = sums[index] + value
	}
	deviations := make([]float64, len(averagingSamples))
	for slot, samples := range averagingSamples {
		total, count := 0.0, 0
		for start := 0; start+2*samples <= len(values); start++ {
			firstMean := (sums[start+samples] - sums[start]) / float64(samples)
			secondMean := (sums[start+2*samples] - sums[start+samples]) / float64(samples)
			total += (secondMean - firstMean) * (secondMean - firstMean)
			count++
		}
		deviations[slot] = math.Sqrt(total / (2 * float64(count)))
	}
	return deviations
}

// risesAfter reports whether the Allan curve clearly rises after its minimum
// at best: some later point exceeds it by more than twice that point's
// statistical uncertainty (about 1 / sqrt(number of independent averages)).
// Without that, the minimum may just be the scatter of the long averages.
func risesAfter(deviations []float64, averagingSamples []int, best, length int) bool {
	for later := best + 1; later < len(deviations); later++ {
		uncertainty := 1 / math.Sqrt(float64(length)/float64(averagingSamples[later]))
		if deviations[later] > deviations[best]*(1+2*uncertainty) {
			return true
		}
	}
	return false
}

// stepResponse runs a unit step through the filter stages (no rejection) and
// returns the 10-90 % rise time and the delay of the 50 % point in seconds,
// and the overshoot as a fraction of the step.
func stepResponse(settings ProcessingSettings) (riseTime, overshoot, delay float64) {
	settings.Rejection.Mode = RejectOff
	backward, forward := settings.reach()
	length := max(2000, 4*(backward+forward)+400)
	stepAt := length / 2
	step := make([]float64, length)
	for index := stepAt; index < length; index++ {
		step[index] = 1
	}
	output := runPipeline(step, settings, 0).processed
	crossing := func(level float64) int {
		for index, value := range output {
			if value >= level {
				return index
			}
		}
		return stepAt
	}
	peak := 1.0
	for _, value := range output {
		peak = math.Max(peak, value)
	}
	riseTime = float64(crossing(0.9)-crossing(0.1)) / samplesPerSecond
	delay = float64(crossing(0.5)-stepAt) / samplesPerSecond
	return riseTime, peak - 1, delay
}

// residualCorrelation is the lag-1 autocorrelation of kept - processed:
// zero or negative when the filters remove only noise (a short average of
// white noise gives down to -2/3), clearly positive when they also remove
// slow, real changes.
func residualCorrelation(kept, processed []float64) float64 {
	residual := make([]float64, len(kept))
	sum, count := 0.0, 0
	for index := range kept {
		residual[index] = kept[index] - processed[index]
		if !math.IsNaN(residual[index]) {
			sum += residual[index]
			count++
		}
	}
	if count < 3 {
		return math.NaN()
	}
	mean := sum / float64(count)
	variance, covariance := 0.0, 0.0
	for index, value := range residual {
		if math.IsNaN(value) {
			continue
		}
		variance += (value - mean) * (value - mean)
		if index > 0 && !math.IsNaN(residual[index-1]) {
			covariance += (value - mean) * (residual[index-1] - mean)
		}
	}
	if variance == 0 {
		return 0
	}
	return covariance / variance
}

// noiseCorrelation is the lag-1 autocorrelation of the raw noise itself: the
// kept samples about their 1 s moving median, with spikes beyond
// noiseCorrelationSpikeK robust sd left out. It is the baseline for
// residualCorrelation.
func noiseCorrelation(kept []float64) float64 {
	baseline := movingMedian(kept, secondsToSamples(1), AlignCentred)
	deviations := make([]float64, 0, len(kept))
	for index, value := range kept {
		if !math.IsNaN(value) {
			deviations = append(deviations, math.Abs(value-baseline[index]))
		}
	}
	if len(deviations) == 0 {
		return math.NaN()
	}
	sort.Float64s(deviations)
	limit := noiseCorrelationSpikeK * 1.4826 * medianOfSorted(deviations)
	quiet := make([]float64, len(kept))
	for index, value := range kept {
		quiet[index] = value
		if math.Abs(value-baseline[index]) > limit {
			quiet[index] = math.NaN()
		}
	}
	return residualCorrelation(quiet, baseline)
}

// advise turns the numbers into recommendations.
// Advice is guidance (averaging time); warnings flag settings that hurt the
// measurement.
func (diagnostics Diagnostics) advise(timedSeconds float64) (advice, warnings []string) {
	if diagnostics.AllanStillFalling {
		advice = append(advice, fmt.Sprintf("Averaging still improves at %s: no drift limit in this %s window. "+
			"View a longer stretch to find the best averaging time.", formatSeconds(diagnostics.BestTau),
			formatSeconds(diagnostics.WindowSeconds)))
	} else {
		suggested := diagnostics.BestTau
		if !containsValue(ladderTimedSeconds, suggested) {
			suggested = stepLadder(ladderTimedSeconds, suggested, 1)
		}
		advice = append(advice, fmt.Sprintf("Best averaging time ≈ %s (σ %s fA); beyond it drift dominates. "+
			"Timed length: %s (now %g s).", formatSeconds(diagnostics.BestTau),
			formatFemtoamps(diagnostics.BestAllan, 3), formatSeconds(suggested), timedSeconds))
		if diagnostics.RiseTime > diagnostics.BestTau {
			warnings = append(warnings, fmt.Sprintf("Filter response (%s) is slower than the best averaging time: "+
				"it blurs real changes. Shorten windows or raise the cutoff.", formatSeconds(diagnostics.RiseTime)))
		}
	}
	if diagnostics.ResidualCorrelation > diagnostics.NoiseCorrelation+adviceResidualExcess {
		warnings = append(warnings, fmt.Sprintf("What the filters remove is more correlated (r1 = %.2f) than the "+
			"noise itself (%.2f): they take out real signal too. Shorten windows or raise the cutoff.",
			diagnostics.ResidualCorrelation, diagnostics.NoiseCorrelation))
	}
	if diagnostics.NoiseReduction < adviceNoiseReduction {
		warnings = append(warnings, fmt.Sprintf("Filters reduce sample noise only %.1f×: lengthen windows for a "+
			"smoother trace.", diagnostics.NoiseReduction))
	}
	if !math.IsNaN(diagnostics.ExpectedShare) &&
		diagnostics.RejectedShare > math.Max(adviceRejectionFactor*diagnostics.ExpectedShare, adviceRejectionFloor) {
		warnings = append(warnings, fmt.Sprintf("%.2f %% rejected, Gaussian noise alone gives %.4f %%: real spikes, "+
			"or k is too low.", diagnostics.RejectedShare*100, diagnostics.ExpectedShare*100))
	}
	if len(warnings) == 0 {
		advice = append(advice, "Filters look balanced for this stretch.")
	}
	return advice, warnings
}

// containsValue reports whether value is one of values.
func containsValue(values []float64, value float64) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// formatSeconds shows seconds as "0.25 s", "12 s", "3.5 min" or "1.2 h".
func formatSeconds(seconds float64) string {
	switch {
	case seconds < 10:
		return fmt.Sprintf("%.3g s", seconds)
	case seconds < 120:
		return fmt.Sprintf("%.0f s", seconds)
	case seconds < 7200:
		return fmt.Sprintf("%.2g min", seconds/60)
	}
	return fmt.Sprintf("%.2g h", seconds/3600)
}
