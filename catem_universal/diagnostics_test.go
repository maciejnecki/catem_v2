package main

import (
	"math"
	"strings"
	"testing"
)

// White noise: the Allan deviation falls as sd / sqrt(averaging samples).
func TestAllanWhiteNoise(test *testing.T) {
	values := noisySeries(20000, 1000, 0, 4, 6)
	lengths := []int{1, 4, 16, 100}
	deviations := allanDeviation(values, lengths)
	for slot, samples := range lengths {
		assertClose(test, "allan", deviations[slot], 4/math.Sqrt(float64(samples)), 0.1*4/math.Sqrt(float64(samples)))
	}
}

// White noise plus drift: the Allan curve has a minimum before its end.
func TestAllanFindsDriftLimit(test *testing.T) {
	raw := noisySeries(24000, 1000, 0.002, 4, 7)
	settings := defaultSettings().Processing
	result := runPipeline(raw, settings, 0)
	diagnostics := computeDiagnostics(raw, result, 0, len(raw), settings, 20)
	if !diagnostics.Known || diagnostics.AllanStillFalling {
		test.Fatalf("no drift limit found: best %v s falling %v", diagnostics.BestTau, diagnostics.AllanStillFalling)
	}
	if diagnostics.BestTau < 1 || diagnostics.BestTau > 100 {
		test.Fatalf("best averaging time %v s, expected between 1 and 100 s", diagnostics.BestTau)
	}
	whiteOnly := noisySeries(24000, 1000, 0, 4, 8)
	whiteResult := runPipeline(whiteOnly, settings, 0)
	if white := computeDiagnostics(whiteOnly, whiteResult, 0, len(whiteOnly), settings, 20); !white.AllanStillFalling {
		test.Fatalf("white noise reported a drift limit at %v s", white.BestTau)
	}
}

// Step response: none without filters, 1 s moving average causal (lag) and
// centred (no lag), Butterworth overshoots.
func TestStepResponse(test *testing.T) {
	rise, overshoot, delay := stepResponse(ProcessingSettings{Alignment: AlignCausal})
	if rise != 0 || overshoot != 0 || delay != 0 {
		test.Fatalf("no filters: rise %v overshoot %v delay %v", rise, overshoot, delay)
	}
	mean := []Stage{defaultStage(StageMean)}
	rise, _, delay = stepResponse(ProcessingSettings{Alignment: AlignCausal, Stages: mean})
	assertClose(test, "causal mean rise", rise, 0.8, 0.1)
	assertClose(test, "causal mean delay", delay, 0.5, 0.06)
	_, _, delay = stepResponse(ProcessingSettings{Alignment: AlignCentred, Stages: mean})
	assertClose(test, "centred mean delay", delay, 0, 0.06)
	_, overshoot, _ = stepResponse(ProcessingSettings{Alignment: AlignCausal, Stages: []Stage{defaultStage(StageButterworth)}})
	if overshoot < 0.05 {
		test.Fatalf("4th-order Butterworth overshoot %v, expected about 0.1", overshoot)
	}
}

// What a light filter removes from white noise is not positively correlated
// (a 3-sample average gives exactly -2/3); a heavy filter on a slowly varying
// signal removes correlated signal.
func TestResidualCorrelation(test *testing.T) {
	white := noisySeries(4000, 1000, 0, 4, 9)
	light := movingMean(white, 3, AlignCentred)
	if correlation := residualCorrelation(white, light); math.Abs(correlation-(-2.0/3)) > 0.05 {
		test.Fatalf("light filter residual correlation %v", correlation)
	}
	slow := make([]float64, 4000)
	for index := range slow {
		slow[index] = 1000 + 50*math.Sin(float64(index)/60)
	}
	heavy := movingMean(slow, 401, AlignCentred)
	if correlation := residualCorrelation(slow, heavy); correlation < 0.9 {
		test.Fatalf("heavy filter residual correlation %v, want close to 1", correlation)
	}
}

// Gaps are filled by straight lines and the ends by the nearest sample.
func TestFillGaps(test *testing.T) {
	nan := math.NaN()
	filled := fillGaps([]float64{nan, 2, nan, nan, 8, nan})
	want := []float64{2, 2, 4, 6, 8, 8}
	for index := range want {
		assertClose(test, "filled", filled[index], want[index], 1e-12)
	}
	if fillGaps([]float64{nan, nan}) != nil {
		test.Fatal("all-missing data filled")
	}
}

// Warnings: no filters barely smooth; a heavy filter on a slow signal removes
// real signal; frequent spikes exceed the Gaussian rejection rate. Good
// settings give advice only.
func TestDiagnosticWarnings(test *testing.T) {
	contains := func(warnings []string, fragment string) bool {
		for _, warning := range warnings {
			if strings.Contains(warning, fragment) {
				return true
			}
		}
		return false
	}
	raw := noisySeries(6000, 1000, 0, 4, 12)
	for index := 0; index < len(raw); index++ {
		raw[index] += 30 * math.Sin(float64(index)/150)
		if index%50 == 0 {
			raw[index] += 400
		}
	}
	settings := ProcessingSettings{Alignment: AlignCentred,
		Rejection: RejectionSettings{Mode: RejectNoise, BaselineSeconds: 1, NoiseSeconds: 10, NoiseK: 10}}
	none := computeDiagnostics(raw, runPipeline(raw, settings, 0), 0, len(raw), settings, 20)
	if !contains(none.Warnings, "reduce sample noise only") || !contains(none.Warnings, "rejected") {
		test.Fatalf("no-filter warnings: %q", none.Warnings)
	}
	settings.Stages = []Stage{{Kind: StageMean, Enabled: true, Seconds: 60}}
	heavy := computeDiagnostics(raw, runPipeline(raw, settings, 0), 0, len(raw), settings, 20)
	if !contains(heavy.Warnings, "correlated") {
		test.Fatalf("heavy filter warnings: %q", heavy.Warnings)
	}

	clean := noisySeries(6000, 1000, 0, 4, 13)
	settings.Stages = []Stage{defaultStage(StageMean)}
	good := computeDiagnostics(clean, runPipeline(clean, settings, 0), 0, len(clean), settings, 20)
	if len(good.Warnings) != 0 || !contains(good.Advice, "balanced") {
		test.Fatalf("good settings: warnings %q advice %q", good.Warnings, good.Advice)
	}
}
