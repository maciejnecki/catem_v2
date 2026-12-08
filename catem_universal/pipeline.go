package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// RejectionMode selects how samples are rejected before filtering: noise
// rejects |x - baseline| > k x robust noise sd, level rejects
// |x - baseline| > (k - 1) x |baseline|.
type RejectionMode string

const (
	RejectOff   RejectionMode = "off"
	RejectNoise RejectionMode = "noise"
	RejectLevel RejectionMode = "level"
)

// RejectionSettings: the baseline is a moving median of the raw samples; the
// robust noise sd is 1.4826 x the moving median of |x - baseline|.
type RejectionSettings struct {
	Mode            RejectionMode `json:"mode"`
	BaselineSeconds float64       `json:"baseline_s"`
	NoiseSeconds    float64       `json:"noise_s"`
	NoiseK          float64       `json:"noise_k"`
	LevelK          float64       `json:"level_k"`
}

// StageKind names a filter stage.
type StageKind string

const (
	StageMean        StageKind = "mean"
	StageMedian      StageKind = "median"
	StageExponential StageKind = "ema"
	StageBlock       StageKind = "block"
	StageButterworth StageKind = "butterworth"
	StageSavGol      StageKind = "savgol"
)

// Stage is one filter in the chain. Seconds is the window (mean, median,
// Savitzky-Golay), the time constant (EMA) or the block length (block).
type Stage struct {
	Kind      StageKind `json:"kind"`
	Enabled   bool      `json:"enabled"`
	Seconds   float64   `json:"seconds,omitempty"`
	CutoffHz  float64   `json:"cutoff_hz,omitempty"`
	Order     int       `json:"order,omitempty"`
	PolyOrder int       `json:"poly_order,omitempty"`
}

// ProcessingSettings is the whole chain: rejection, then the stages in order.
type ProcessingSettings struct {
	Alignment Alignment         `json:"alignment"`
	Rejection RejectionSettings `json:"rejection"`
	Stages    []Stage           `json:"stages"`
}

// defaultStage returns a new stage of the given kind with starting values.
func defaultStage(kind StageKind) Stage {
	stage := Stage{Kind: kind, Enabled: true}
	switch kind {
	case StageMean, StageMedian:
		stage.Seconds = 1
	case StageExponential:
		stage.Seconds = 2
	case StageBlock:
		stage.Seconds = 5
	case StageButterworth:
		stage.CutoffHz = 0.5
		stage.Order = 4
	case StageSavGol:
		stage.Seconds = 2
		stage.PolyOrder = 2
	}
	return stage
}

// stageNames are the display names of the stage kinds.
var stageNames = map[StageKind]string{
	StageMean:        "Moving average",
	StageMedian:      "Moving median",
	StageExponential: "Exponential (EMA)",
	StageBlock:       "Block average",
	StageButterworth: "Butterworth low-pass",
	StageSavGol:      "Savitzky-Golay",
}

// apply runs the stage over input; origin is the session index of input[0].
func (stage Stage) apply(input []float64, alignment Alignment, origin int) []float64 {
	switch stage.Kind {
	case StageMean:
		return movingMean(input, secondsToSamples(stage.Seconds), alignment)
	case StageMedian:
		return movingMedian(input, secondsToSamples(stage.Seconds), alignment)
	case StageExponential:
		return runRecursive(input, func() []recursiveSection { return newExponential(stage.Seconds) }, alignment)
	case StageBlock:
		return blockMean(input, secondsToSamples(stage.Seconds), origin)
	case StageButterworth:
		return runRecursive(input, func() []recursiveSection { return newButterworth(stage.CutoffHz, stage.Order) },
			alignment)
	case StageSavGol:
		return savitzkyGolay(input, secondsToSamples(stage.Seconds), stage.PolyOrder, alignment)
	}
	return input
}

// reach returns how many samples before and after an output the stage looks
// at. Recursive filters have no hard limit; their reach is where the effect
// of a sample has decayed to about e^-10 (EMA: 10 time constants;
// Butterworth: order / cutoff seconds, about 10 time constants of its
// slowest pole pair).
func (stage Stage) reach(alignment Alignment) (backward, forward int) {
	switch stage.Kind {
	case StageMean, StageMedian, StageSavGol:
		return windowReach(secondsToSamples(stage.Seconds), alignment)
	case StageBlock:
		samples := secondsToSamples(stage.Seconds)
		return samples - 1, samples - 1
	case StageExponential, StageButterworth:
		settle := secondsToSamples(10 * stage.Seconds)
		if stage.Kind == StageButterworth {
			settle = secondsToSamples(float64(stage.Order) / stage.CutoffHz)
		}
		if alignment == AlignCentred {
			return settle, settle
		}
		return settle, 0
	}
	return 0, 0
}

// reach returns the total samples before and after an output that the whole
// chain looks at: the sum over rejection and the enabled stages.
func (settings ProcessingSettings) reach() (backward, forward int) {
	rejection := settings.Rejection
	if rejection.Mode != RejectOff {
		backward, forward = windowReach(secondsToSamples(rejection.BaselineSeconds), settings.Alignment)
		if rejection.Mode == RejectNoise {
			noiseBackward, noiseForward := windowReach(secondsToSamples(rejection.NoiseSeconds), settings.Alignment)
			backward, forward = backward+noiseBackward, forward+noiseForward
		}
	}
	for _, stage := range settings.Stages {
		if stage.Enabled {
			stageBackward, stageForward := stage.reach(settings.Alignment)
			backward, forward = backward+stageBackward, forward+stageForward
		}
	}
	return backward, forward
}

// describe is a one-line summary of the chain for the CSV files (no commas).
func (settings ProcessingSettings) describe() string {
	parts := []string{string(settings.Alignment)}
	rejection := settings.Rejection
	switch rejection.Mode {
	case RejectNoise:
		parts = append(parts, fmt.Sprintf("reject |x-base| > %g x noise sd (base median %g s; noise %g s)",
			rejection.NoiseK, rejection.BaselineSeconds, rejection.NoiseSeconds))
	case RejectLevel:
		parts = append(parts, fmt.Sprintf("reject |x-base| > (%g-1) x |base| (base median %g s)",
			rejection.LevelK, rejection.BaselineSeconds))
	default:
		parts = append(parts, "no rejection")
	}
	for _, stage := range settings.Stages {
		if stage.Enabled {
			parts = append(parts, stage.describe())
		}
	}
	return strings.Join(parts, "; ")
}

// describe is a short summary of one stage.
func (stage Stage) describe() string {
	switch stage.Kind {
	case StageExponential:
		return fmt.Sprintf("EMA tau %g s", stage.Seconds)
	case StageButterworth:
		return fmt.Sprintf("Butterworth order %d %g Hz", stage.Order, stage.CutoffHz)
	case StageSavGol:
		return fmt.Sprintf("Savitzky-Golay %g s order %d", stage.Seconds, stage.PolyOrder)
	}
	return fmt.Sprintf("%s %g s", strings.ToLower(stageNames[stage.Kind]), stage.Seconds)
}

// pipelineResult holds, per sample: the kept samples (rejected and missing =
// NaN), the rejection flags, the rejection baseline (nil when off) and the
// fully processed signal. That signal is shown as "Filtered" in the UI and
// files; "Processed" on screen is the derived trace (see the naming note in
// derived.go).
type pipelineResult struct {
	kept      []float64
	rejected  []bool
	baseline  []float64
	processed []float64
}

// runPipeline runs rejection and then every enabled stage over raw; origin
// is the session index of raw[0].
func runPipeline(raw []float64, settings ProcessingSettings, origin int) pipelineResult {
	result := applyRejection(raw, settings.Rejection, settings.Alignment)
	signal := result.kept
	for _, stage := range settings.Stages {
		if stage.Enabled {
			signal = stage.apply(signal, settings.Alignment, origin)
		}
	}
	result.processed = signal
	return result
}

// applyRejection marks the samples that the rejection rule throws out and
// returns the kept samples with those set to NaN.
func applyRejection(raw []float64, settings RejectionSettings, alignment Alignment) pipelineResult {
	result := pipelineResult{kept: make([]float64, len(raw)), rejected: make([]bool, len(raw))}
	copy(result.kept, raw)
	if settings.Mode == RejectOff {
		return result
	}
	result.baseline = movingMedian(raw, secondsToSamples(settings.BaselineSeconds), alignment)
	residual := make([]float64, len(raw))
	for index, value := range raw {
		residual[index] = math.Abs(value - result.baseline[index])
	}

	// Each mode gives a per-sample limit on |x - baseline|
	limit := make([]float64, len(raw))
	if settings.Mode == RejectNoise {
		noise := movingMedian(residual, secondsToSamples(settings.NoiseSeconds), alignment)
		for index := range limit {
			limit[index] = settings.NoiseK * 1.4826 * noise[index]
		}
	} else {
		for index := range limit {
			limit[index] = (settings.LevelK - 1) * math.Abs(result.baseline[index])
		}
	}

	for index := range raw {
		if residual[index] > limit[index] && limit[index] > 0 {
			result.rejected[index] = true
			result.kept[index] = math.NaN()
		}
	}
	return result
}

// Processor keeps the pipeline output for a growing raw series. A settings
// change recomputes everything; new samples recompute only the tail that
// they can affect (the chain's forward reach), using enough earlier samples
// (its backward reach) for the recomputed outputs to match a full run.
type Processor struct {
	settingsKey string
	length      int
	result      pipelineResult
}

// Update brings the output up to date with raw and settings.
func (processor *Processor) Update(raw []float64, settings ProcessingSettings) {
	encoded, _ := json.Marshal(settings)
	key := string(encoded)
	if key != processor.settingsKey || len(raw) < processor.length {
		processor.settingsKey = key
		processor.result = runPipeline(raw, settings, 0)
		processor.length = len(raw)
		return
	}
	if len(raw) == processor.length {
		return
	}

	// Recompute from the first output the new samples can change
	backward, forward := settings.reach()
	start := max(0, processor.length-forward)
	inputStart := max(0, start-backward)
	part := runPipeline(raw[inputStart:], settings, inputStart)
	offset := start - inputStart
	result := &processor.result
	result.kept = append(result.kept[:start], part.kept[offset:]...)
	result.rejected = append(result.rejected[:start], part.rejected[offset:]...)
	result.processed = append(result.processed[:start], part.processed[offset:]...)
	if part.baseline != nil {
		result.baseline = append(result.baseline[:start], part.baseline[offset:]...)
	}
	processor.length = len(raw)
}

// ProvisionalFrom is the first sample whose output can still change when
// more samples arrive.
func (processor *Processor) ProvisionalFrom(settings ProcessingSettings) int {
	_, forward := settings.reach()
	return max(0, processor.length-forward)
}
