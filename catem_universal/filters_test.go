package main

import (
	"math"
	"math/rand"
	"testing"
)

// constantSeries returns length copies of value.
func constantSeries(length int, value float64) []float64 {
	series := make([]float64, length)
	for index := range series {
		series[index] = value
	}
	return series
}

// assertClose fails when got and want differ by more than tolerance (NaN equals NaN).
func assertClose(test *testing.T, label string, got, want, tolerance float64) {
	test.Helper()
	if math.IsNaN(got) && math.IsNaN(want) {
		return
	}
	if math.IsNaN(got) || math.IsNaN(want) || math.Abs(got-want) > tolerance {
		test.Fatalf("%s: got %v, want %v", label, got, want)
	}
}

// Every filter leaves a constant (DC) signal unchanged, in both alignments.
func TestFiltersKeepConstant(test *testing.T) {
	input := constantSeries(400, 1234.5)
	input[50] = math.NaN()
	for _, alignment := range []Alignment{AlignCentred, AlignCausal} {
		for _, kind := range []StageKind{StageMean, StageMedian, StageExponential, StageBlock, StageButterworth,
			StageSavGol} {
			output := defaultStage(kind).apply(input, alignment, 0)
			for index, value := range output {
				if index == 50 && math.IsNaN(value) {
					continue
				}
				assertClose(test, string(kind)+" "+string(alignment), value, 1234.5, 1e-6)
			}
		}
	}
}

// Moving average over 3 samples: centred and causal values.
func TestMovingMean(test *testing.T) {
	input := []float64{1, 2, 3, 4, 5}
	centred := movingMean(input, 3, AlignCentred)
	causal := movingMean(input, 3, AlignCausal)
	wantCentred := []float64{1.5, 2, 3, 4, 4.5}
	wantCausal := []float64{1, 1.5, 2, 3, 4}
	for index := range input {
		assertClose(test, "centred", centred[index], wantCentred[index], 1e-12)
		assertClose(test, "causal", causal[index], wantCausal[index], 1e-12)
	}
}

// A moving median removes a single spike completely.
func TestMovingMedianRemovesSpike(test *testing.T) {
	input := constantSeries(21, 10)
	input[10] = 1000
	output := movingMedian(input, 5, AlignCentred)
	for _, value := range output {
		assertClose(test, "median", value, 10, 0)
	}
}

// Blocks are counted from the session start, also for a slice that starts mid-block.
func TestBlockMeanOrigin(test *testing.T) {
	input := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	full := blockMean(input, 4, 0)
	part := blockMean(input[2:], 4, 2)
	assertClose(test, "first block", full[0], 2.5, 1e-12)
	assertClose(test, "second block", full[4], 6.5, 1e-12)
	assertClose(test, "part second block", part[2], 6.5, 1e-12)
	assertClose(test, "part cut first block", part[0], 3.5, 1e-12)
	shifted := blockMean(input[1:], 4, 1)
	assertClose(test, "shifted first block", shifted[0], 3, 1e-12)
	assertClose(test, "shifted second block", shifted[3], 6.5, 1e-12)
}

// A 4th-order Butterworth at 0.5 Hz strongly attenuates a 5 Hz sine.
func TestButterworthAttenuates(test *testing.T) {
	input := make([]float64, 2000)
	for index := range input {
		input[index] = 100 * math.Sin(2*math.Pi*5*float64(index)/samplesPerSecond)
	}
	stage := Stage{Kind: StageButterworth, Enabled: true, CutoffHz: 0.5, Order: 4}
	output := stage.apply(input, AlignCausal, 0)
	peak := 0.0
	for _, value := range output[1000:] {
		peak = math.Max(peak, math.Abs(value))
	}
	if peak > 0.1 {
		test.Fatalf("5 Hz amplitude %v after the 0.5 Hz filter, want < 0.1", peak)
	}
}

// Savitzky-Golay of order 2 reproduces a parabola exactly, including the
// edges and around missing samples.
func TestSavitzkyGolayKeepsParabola(test *testing.T) {
	input := make([]float64, 60)
	for index := range input {
		time := float64(index)
		input[index] = 3 + 0.5*time - 0.02*time*time
	}
	want := append([]float64(nil), input...)
	input[30] = math.NaN()
	for _, alignment := range []Alignment{AlignCentred, AlignCausal} {
		output := savitzkyGolay(input, 9, 2, alignment)
		for index := range output {
			if index == 30 {
				continue
			}
			assertClose(test, "savgol "+string(alignment), output[index], want[index], 1e-6)
		}
	}
}

// Noise rejection drops a 20 sd spike and keeps the noisy baseline.
func TestRejectNoise(test *testing.T) {
	random := rand.New(rand.NewSource(1))
	raw := make([]float64, 600)
	for index := range raw {
		raw[index] = 500 + random.NormFloat64()
	}
	raw[300] += 20
	settings := RejectionSettings{Mode: RejectNoise, BaselineSeconds: 1, NoiseSeconds: 10, NoiseK: 8}
	result := applyRejection(raw, settings, AlignCentred)
	if !result.rejected[300] {
		test.Fatal("spike not rejected")
	}
	rejected := 0
	for _, flag := range result.rejected {
		if flag {
			rejected++
		}
	}
	if rejected != 1 {
		test.Fatalf("%d samples rejected, want 1", rejected)
	}
}

// Level rejection with k = 1.5 drops samples more than 50 % away from the baseline.
func TestRejectLevel(test *testing.T) {
	raw := constantSeries(100, 200)
	raw[40] = 310
	raw[60] = 280
	raw[80] = 90
	settings := RejectionSettings{Mode: RejectLevel, BaselineSeconds: 1, LevelK: 1.5}
	result := applyRejection(raw, settings, AlignCentred)
	if !result.rejected[40] || result.rejected[60] || !result.rejected[80] {
		test.Fatalf("rejected 40 %v 60 %v 80 %v, want true false true", result.rejected[40], result.rejected[60],
			result.rejected[80])
	}
}

// The incremental processor matches a full run while samples arrive in chunks.
func TestProcessorMatchesFullRun(test *testing.T) {
	random := rand.New(rand.NewSource(2))
	raw := make([]float64, 3000)
	for index := range raw {
		raw[index] = 1000 + 50*math.Sin(float64(index)/200) + 3*random.NormFloat64()
		if index%97 == 0 {
			raw[index] += 300
		}
		if index%211 == 0 {
			raw[index] = math.NaN()
		}
	}
	for _, alignment := range []Alignment{AlignCentred, AlignCausal} {
		settings := ProcessingSettings{
			Alignment: alignment,
			Rejection: RejectionSettings{Mode: RejectNoise, BaselineSeconds: 1, NoiseSeconds: 5, NoiseK: 6},
			Stages: []Stage{defaultStage(StageMedian), defaultStage(StageBlock), defaultStage(StageSavGol),
				defaultStage(StageExponential), defaultStage(StageButterworth)},
		}
		var processor Processor
		for length := 0; length <= len(raw); length += 37 {
			processor.Update(raw[:length], settings)
		}
		processor.Update(raw, settings)
		full := runPipeline(raw, settings, 0)
		for index := range raw {
			if processor.result.rejected[index] != full.rejected[index] {
				test.Fatalf("%s: rejection differs at %d", alignment, index)
			}
			assertClose(test, string(alignment)+" processed", processor.result.processed[index], full.processed[index],
				1e-3)
		}
	}
}

// Segments far off the plot are clipped to the visible rows, keeping their slope.
func TestClipSegmentToRows(test *testing.T) {
	start, end, visible := clipSegmentToRows(0, 50, 10, -1e9, 0, 100)
	if !visible {
		test.Fatal("segment into the plot reported invisible")
	}
	assertClose(test, "start row", float64(start.Y), 50, 1e-6)
	assertClose(test, "exit row", float64(end.Y), 0, 1e-6)
	assertClose(test, "exit column", float64(end.X), 10*50/(1e9+50), 1e-6)
	if _, _, visible := clipSegmentToRows(0, -5e8, 10, -1e9, 0, 100); visible {
		test.Fatal("segment wholly above the plot reported visible")
	}
	start, end, visible = clipSegmentToRows(0, -1e9, 10, 1e9, 0, 100)
	if !visible {
		test.Fatal("crossing segment reported invisible")
	}
	assertClose(test, "crossing start row", float64(start.Y), 0, 1e-3)
	assertClose(test, "crossing end row", float64(end.Y), 100, 1e-3)
}
