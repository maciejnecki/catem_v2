package main

import (
	"math"
	"path/filepath"
	"slices"
	"sort"
	"time"
)

// Events are sigmoid steps in a signal: a stable level, a sharp change and
// a new stable level. The detector finds them in the filtered light detector
// trace and in the S9705 Hz trace; a fitted logistic gives each its levels,
// steepness and time, and the trained model names the kind of event from
// those features (see EventModel). Unmatched steps are "unclassified".

// Signals an event can be found in, and the type of an unmatched event.
const (
	eventSignalLight  = "light"
	eventSignalS9705  = "s9705"
	eventUnclassified = "unclassified"
)

// eventSignalNames are the signals' captions on screen.
var eventSignalNames = map[string]string{eventSignalLight: "Light detector", eventSignalS9705: "S9705"}

// eventSignalUnits are the signals' units, for rates on screen.
var eventSignalUnits = map[string]string{eventSignalLight: "fA", eventSignalS9705: "Hz"}

// Detection and fit limits: a fit is accepted from minimumRSquared; a
// plateau is stable while the drift of its fitted line stays within
// plateauDriftLimit x its noise sd; the fit runs at most fitIterations
// steps; eventExamplesKept newest examples of a type make up its model.
const (
	minimumRSquared   = 0.9
	plateauDriftLimit = 3.0
	fitIterations     = 60
	eventExamplesKept = 50
)

// tenToNinety is the 10-90 % width of a logistic in units of its tau.
var tenToNinety = 2 * math.Log(9)

// SigmoidFit is a logistic fitted over samples: Low before, High after, Mid
// the sample position of the half-way point, Tau its time constant in
// samples, with the share of the variance it explains. OK is false when no
// fit was possible.
type SigmoidFit struct {
	Low, High float64
	Mid, Tau  float64
	RSquared  float64
	OK        bool
}

// Step is the change of level, signed.
func (fit SigmoidFit) Step() float64 {
	return fit.High - fit.Low
}

// RatePerSecond is the steepest rate of change, signed, per second.
func (fit SigmoidFit) RatePerSecond() float64 {
	return fit.Step() / (4 * fit.Tau) * samplesPerSecond
}

// WidthSeconds is the 10-90 % duration of the change.
func (fit SigmoidFit) WidthSeconds() float64 {
	return tenToNinety * fit.Tau / samplesPerSecond
}

// Edges are the sample positions where the change is 10 % and 90 % done.
func (fit SigmoidFit) Edges() (start, end float64) {
	half := tenToNinety / 2 * fit.Tau
	return fit.Mid - half, fit.Mid + half
}

// sigmoidAt is the logistic's value at sample position x.
func sigmoidAt(x, low, high, mid, tau float64) float64 {
	return low + (high-low)/(1+math.Exp(-(x-mid)/tau))
}

// fitSigmoid fits a logistic to the non-NaN values in [start, end) by
// Levenberg-Marquardt. The start guess takes the levels from the medians of
// the first and last fifth, the half-way point from how many samples lie
// nearer the end level, and a tau of a twentieth of the span.
func fitSigmoid(values []float64, start, end int) SigmoidFit {
	start, end = max(start, 0), min(end, len(values))
	positions, levels := []float64{}, []float64{}
	for index := start; index < end; index++ {
		if !math.IsNaN(values[index]) {
			positions, levels = append(positions, float64(index)), append(levels, values[index])
		}
	}
	if len(levels) < 8 {
		return SigmoidFit{}
	}

	// Start guess
	edge := max(1, len(levels)/5)
	low := medianOf(levels[:edge])
	high := medianOf(levels[len(levels)-edge:])
	nearHigh := 0
	for _, level := range levels {
		if math.Abs(level-high) < math.Abs(level-low) {
			nearHigh++
		}
	}
	span := float64(end - start)
	parameters := [4]float64{low, high, float64(end) - float64(nearHigh)*span/float64(len(levels)),
		math.Max(span/20, 0.5)}
	clampSigmoid(&parameters, start, end)

	// Levenberg-Marquardt steps: a lower cost is kept and lambda lowered,
	// a higher one is refused and lambda raised
	cost := sigmoidCost(positions, levels, parameters)
	lambda := 1e-3
	for iteration := 0; iteration < fitIterations && lambda < 1e12; iteration++ {
		normal, gradient := sigmoidNormalEquations(positions, levels, parameters)
		for lambda < 1e12 {
			matrix := make([][]float64, 4)
			for row := range matrix {
				matrix[row] = make([]float64, 5)
				copy(matrix[row], normal[row][:])
				matrix[row][row] += lambda * (normal[row][row] + 1e-12)
				matrix[row][4] = gradient[row]
			}
			step, solved := solveLinear(matrix)
			if !solved {
				lambda *= 4
				continue
			}
			candidate := parameters
			for index := range candidate {
				candidate[index] += step[index]
			}
			clampSigmoid(&candidate, start, end)
			candidateCost := sigmoidCost(positions, levels, candidate)
			if candidateCost < cost {
				improvement := (cost - candidateCost) / math.Max(cost, 1e-300)
				parameters, cost, lambda = candidate, candidateCost, math.Max(lambda/3, 1e-9)
				if improvement < 1e-10 {
					iteration = fitIterations
				}
				break
			}
			lambda *= 4
		}
	}

	// Share of the variance explained
	mean := 0.0
	for _, level := range levels {
		mean += level
	}
	mean /= float64(len(levels))
	total := 0.0
	for _, level := range levels {
		total += (level - mean) * (level - mean)
	}
	rSquared := 0.0
	if total > 0 {
		rSquared = 1 - cost/total
	}
	return SigmoidFit{Low: parameters[0], High: parameters[1], Mid: parameters[2], Tau: parameters[3],
		RSquared: rSquared, OK: true}
}

// clampSigmoid keeps the half-way point inside [start, end) and tau
// between a quarter sample and the span.
func clampSigmoid(parameters *[4]float64, start, end int) {
	parameters[2] = math.Min(math.Max(parameters[2], float64(start)), float64(end-1))
	parameters[3] = math.Min(math.Max(parameters[3], 0.25), float64(end-start))
}

// sigmoidCost is the sum of squared residuals of the logistic.
func sigmoidCost(positions, levels []float64, parameters [4]float64) float64 {
	cost := 0.0
	for index, position := range positions {
		residual := levels[index] - sigmoidAt(position, parameters[0], parameters[1], parameters[2], parameters[3])
		cost += residual * residual
	}
	return cost
}

// sigmoidNormalEquations are JᵀJ and Jᵀr of the logistic's residuals r for
// its parameters (low, high, mid, tau).
func sigmoidNormalEquations(positions, levels []float64, parameters [4]float64) (normal [4][4]float64,
	gradient [4]float64) {
	low, high, mid, tau := parameters[0], parameters[1], parameters[2], parameters[3]
	for index, position := range positions {
		share := 1 / (1 + math.Exp(-(position-mid)/tau))
		slope := (high - low) * share * (1 - share) / tau
		derivatives := [4]float64{1 - share, share, -slope, -slope * (position - mid) / tau}
		residual := levels[index] - (low + (high-low)*share)
		for row := range 4 {
			gradient[row] += derivatives[row] * residual
			for column := range 4 {
				normal[row][column] += derivatives[row] * derivatives[column]
			}
		}
	}
	return normal, gradient
}

// medianOf is the median of values, which it leaves unchanged.
func medianOf(values []float64) float64 {
	sorted := slices.Clone(values)
	sort.Float64s(sorted)
	return medianOfSorted(sorted)
}

// EventFeatures describe a fitted event for matching it to a type: the
// direction of the step (+1 up, -1 down), the natural logs of the size of
// the step and of its steepest rate (signal units and per second), and the
// seconds from the cycle start (the session start without one) to its
// half-way point.
type EventFeatures struct {
	Direction    int     `json:"direction"`
	LogStep      float64 `json:"log_step"`
	LogRate      float64 `json:"log_rate"`
	CycleSeconds float64 `json:"cycle_s"`
}

// eventFeatureFloors are the smallest spreads a type's features are judged
// by, so a type with one or two examples still matches near neighbours: a
// third of a log unit for the step and the rate, 30 s for the time.
var eventFeatureFloors = [3]float64{0.3, 0.3, 30}

// featuresOf are a fit's features, with time counted from sample cycleStart.
func featuresOf(fit SigmoidFit, cycleStart int) EventFeatures {
	direction := 1
	if fit.Step() < 0 {
		direction = -1
	}
	return EventFeatures{
		Direction:    direction,
		LogStep:      math.Log(math.Abs(fit.Step())),
		LogRate:      math.Log(math.Abs(fit.RatePerSecond())),
		CycleSeconds: (fit.Mid - float64(cycleStart)) / samplesPerSecond,
	}
}

// vector is the features compared with a type's, in eventFeatureFloors order.
func (features EventFeatures) vector() [3]float64 {
	return [3]float64{features.LogStep, features.LogRate, features.CycleSeconds}
}

// EventExample is one event the user labelled: its type, the signal it was
// in, its features, and where it came from (file name and sample span).
type EventExample struct {
	Type     string        `json:"type"`
	Signal   string        `json:"signal"`
	Features EventFeatures `json:"features"`
	Source   string        `json:"source"`
	Start    int           `json:"start"`
	End      int           `json:"end"`
	Added    time.Time     `json:"added"`
}

// EventModel is every labelled example, oldest first, saved as
// event_models.json in the data folder. Each type is judged by its newest
// eventExamplesKept examples in one signal, so older examples fade out as
// new ones come and a bad one can be deleted.
type EventModel struct {
	Examples []EventExample `json:"examples"`
}

// eventModelPath is the model file in the data folder.
func eventModelPath(directory string) string {
	return filepath.Join(directory, "event_models.json")
}

// loadEventModel reads the model file; a missing or unreadable file gives
// an empty model.
func loadEventModel(directory string) EventModel {
	var model EventModel
	if readJSONFile(eventModelPath(directory), &model) != nil {
		return EventModel{}
	}
	return model
}

// saveEventModel writes the model file, creating the data folder if needed.
func saveEventModel(directory string, model EventModel) error {
	return writeJSONFile(directory, filepath.Base(eventModelPath(directory)), model)
}

// typeNames are the model's type names in signal, sorted.
func (model EventModel) typeNames(signal string) []string {
	return sortedTypeNames(model.Examples, signal, func(example EventExample) (string, string) {
		return example.Signal, example.Type
	})
}

// typeCount is how many types the model has across both signals.
func (model EventModel) typeCount() int {
	return len(model.typeNames(eventSignalLight)) + len(model.typeNames(eventSignalS9705))
}

// eventTypeStats are one type's direction and its features' means and
// spreads (each at least its floor).
type eventTypeStats struct {
	direction      int
	mean, spread   [3]float64
	exampleCount   int
	directionKnown bool
}

// statsFor are the statistics of type in signal from its newest
// eventExamplesKept examples; the direction is the most common one.
func (model EventModel) statsFor(signal, eventType string) eventTypeStats {
	vectors, directionSum := [][3]float64{}, 0
	for index := len(model.Examples) - 1; index >= 0 && len(vectors) < eventExamplesKept; index-- {
		example := model.Examples[index]
		if example.Signal == signal && example.Type == eventType {
			vectors = append(vectors, example.Features.vector())
			directionSum += example.Features.Direction
		}
	}
	stats := eventTypeStats{exampleCount: len(vectors), direction: 1, directionKnown: len(vectors) > 0}
	if directionSum < 0 {
		stats.direction = -1
	}
	for feature := range 3 {
		sum := 0.0
		for _, vector := range vectors {
			sum += vector[feature]
		}
		mean := sum / float64(max(1, len(vectors)))
		squares := 0.0
		for _, vector := range vectors {
			squares += (vector[feature] - mean) * (vector[feature] - mean)
		}
		spread := 0.0
		if len(vectors) > 1 {
			spread = math.Sqrt(squares / float64(len(vectors)-1))
		}
		stats.mean[feature], stats.spread[feature] = mean, math.Max(spread, eventFeatureFloors[feature])
	}
	return stats
}

// distance is how far features lie from the type: the RMS over the features
// of the difference in units of the type's spread; +Inf when the direction
// differs.
func (stats eventTypeStats) distance(features EventFeatures) float64 {
	if !stats.directionKnown || features.Direction != stats.direction {
		return math.Inf(1)
	}
	vector, squares := features.vector(), 0.0
	for feature := range 3 {
		difference := (vector[feature] - stats.mean[feature]) / stats.spread[feature]
		squares += difference * difference
	}
	return math.Sqrt(squares / 3)
}

// classify names the type in signal nearest to features, with its distance,
// when that is within tolerance; else eventUnclassified and NaN.
func (model EventModel) classify(signal string, features EventFeatures, tolerance float64) (string, float64) {
	bestType, bestDistance := eventUnclassified, math.Inf(1)
	for _, name := range model.typeNames(signal) {
		if distance := model.statsFor(signal, name).distance(features); distance < bestDistance {
			bestType, bestDistance = name, distance
		}
	}
	if bestDistance > tolerance {
		return eventUnclassified, math.NaN()
	}
	return bestType, bestDistance
}

// DetectedEvent is an event found in a signal: its type, the samples where
// the change is 10 %, 50 % and 90 % done, the levels before and after, the
// steepest rate per second (signed) and the distance to its type (NaN when
// unclassified).
type DetectedEvent struct {
	Signal          string
	Type            string
	Start, Mid, End int
	From, To        float64
	RatePerSecond   float64
	Score           float64
}

// newDetectedEvent names a fit found in signal with the model; shift moves
// the fit in time first (the S9705 trace trails its counts by half a gate),
// and the time feature counts from the latest cycle start before it.
func newDetectedEvent(signal string, fit SigmoidFit, shift float64, cycleStart func(index int) int,
	model EventModel, tolerance float64) DetectedEvent {
	fit.Mid += shift
	mid := int(math.Round(fit.Mid))
	eventType, score := model.classify(signal, featuresOf(fit, cycleStart(mid)), tolerance)
	start, end := fit.Edges()
	return DetectedEvent{Signal: signal, Type: eventType, Start: int(math.Floor(start)), Mid: mid,
		End: int(math.Ceil(end)), From: fit.Low, To: fit.High, RatePerSecond: fit.RatePerSecond(), Score: score}
}

// detectorParameters are the detector's settings in samples: how long a
// plateau must be stable, how long a change may take, the smallest step in
// plateau noise sds, and the smallest noise sd counted (so a flat trace
// does not make every wiggle an event).
type detectorParameters struct {
	plateau, maxTransition int
	minStep, noiseFloor    float64
}

// detectorParametersFor are settings' parameters with noiseFloor.
func detectorParametersFor(settings EventSettings, noiseFloor float64) detectorParameters {
	return detectorParameters{
		plateau:       max(4, secondsToSamples(settings.PlateauSeconds)),
		maxTransition: max(1, secondsToSamples(settings.MaxTransitionSeconds)),
		minStep:       settings.MinStep,
		noiseFloor:    noiseFloor,
	}
}

// plateauStats are a window's mean, the sd of its values around their
// fitted line (at least the noise floor), and whether it is stable: enough
// values, and the line's drift across the window within plateauDriftLimit
// noise sds.
type plateauStats struct {
	mean, noise float64
	stable      bool
}

// measurePlateau measures the non-NaN values in [start, end).
func measurePlateau(values []float64, start, end int, noiseFloor float64) plateauStats {
	slope, count := lineSlope(values, start, end)
	if count < 3 || count < (end-start)/2 || math.IsNaN(slope) {
		return plateauStats{}
	}
	sumValue, sumPosition := 0.0, 0.0
	for index := start; index < end; index++ {
		if !math.IsNaN(values[index]) {
			sumValue, sumPosition = sumValue+values[index], sumPosition+float64(index-start)
		}
	}
	mean, meanPosition := sumValue/float64(count), sumPosition/float64(count)
	squares := 0.0
	for index := start; index < end; index++ {
		if !math.IsNaN(values[index]) {
			residual := values[index] - (mean + slope*(float64(index-start)-meanPosition))
			squares += residual * residual
		}
	}
	noise := math.Max(math.Sqrt(squares/float64(count-2)), noiseFloor)
	drift := math.Abs(slope) * float64(end-start-1)
	return plateauStats{mean: mean, noise: noise, stable: drift <= plateauDriftLimit*noise}
}

// detectorState is where the detector is: no stable plateau yet, on a
// stable plateau (the reference), or moving away from it.
type detectorState int

const (
	detectorSearching detectorState = iota
	detectorSteady
	detectorMoving
)

// EventDetector finds events in one signal as its samples become final,
// using past samples only. On a stable reference plateau it waits for the
// signal to leave the reference's band (half the smallest step); then it
// waits for a new stable plateau. A new plateau at least minStep noise sds
// away, reached within maxTransition, is fitted from the reference plateau
// to the new one; a fit with R² from minimumRSquared, a 10-90 % width
// within maxTransition and a step of at least minStep noise sds is an
// event. A return into the band, or no plateau within maxTransition, ends
// the wait. next is the first sample not yet looked at.
type EventDetector struct {
	next         int
	state        detectorState
	reference    plateauStats
	referenceEnd int
}

// Scan looks at samples up to final (exclusive) and returns the fits of the
// events found.
func (detector *EventDetector) Scan(values []float64, final int, parameters detectorParameters) []SigmoidFit {
	found := []SigmoidFit{}
	final = min(final, len(values))
	for ; detector.next < final; detector.next++ {
		end := detector.next + 1
		if end < parameters.plateau {
			continue
		}
		value := values[detector.next]
		band := parameters.minStep / 2 * detector.reference.noise
		switch detector.state {
		case detectorSearching:
			if plateau := measurePlateau(values, end-parameters.plateau, end, parameters.noiseFloor); plateau.stable {
				detector.reference, detector.referenceEnd, detector.state = plateau, end, detectorSteady
			}
		case detectorSteady:
			if math.IsNaN(value) {
				continue
			}
			if math.Abs(value-detector.reference.mean) > band {
				detector.state = detectorMoving
				continue
			}
			if plateau := measurePlateau(values, end-parameters.plateau, end, parameters.noiseFloor); plateau.stable {
				detector.reference, detector.referenceEnd = plateau, end
			}
		case detectorMoving:
			if end-detector.referenceEnd > parameters.maxTransition+parameters.plateau {
				detector.state = detectorSearching
				continue
			}
			if !math.IsNaN(value) && math.Abs(value-detector.reference.mean) <= band {
				detector.state = detectorSteady
				continue
			}
			plateau := measurePlateau(values, end-parameters.plateau, end, parameters.noiseFloor)
			if !plateau.stable || end-parameters.plateau < detector.referenceEnd {
				continue
			}
			if fit, accepted := detector.confirm(values, plateau, end, parameters); accepted {
				found = append(found, fit)
			}
			detector.reference, detector.referenceEnd, detector.state = plateau, end, detectorSteady
		}
	}
	return found
}

// confirm fits the change from the reference plateau to the new plateau
// ending at end and reports whether it is an event.
func (detector *EventDetector) confirm(values []float64, plateau plateauStats, end int,
	parameters detectorParameters) (SigmoidFit, bool) {
	noise := math.Max(detector.reference.noise, plateau.noise)
	minimum := parameters.minStep * noise
	if math.Abs(plateau.mean-detector.reference.mean) < minimum {
		return SigmoidFit{}, false
	}
	fit := fitSigmoid(values, detector.referenceEnd-parameters.plateau, end)
	accepted := fit.OK && fit.RSquared >= minimumRSquared && math.Abs(fit.Step()) >= minimum &&
		tenToNinety*fit.Tau <= float64(parameters.maxTransition)
	return fit, accepted
}
