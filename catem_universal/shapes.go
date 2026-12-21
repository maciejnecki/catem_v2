package main

import (
	"math"
	"path/filepath"
	"time"
)

// Shapes are arbitrary signal shapes trained by example, separate from the
// sigmoid events (events.go), which stay the main signal. Each example keeps
// its selected samples as a template. The detector slides every template,
// at a few time-stretches, over the signal and scores each window by its
// Pearson correlation with the template, so the size and the baseline of a
// shape do not matter, only its form. A window scoring from the smallest
// correlation is a match; of overlapping matches the best is kept.

// Shape detection limits: each type uses its newest shapeExamplesKept
// examples; a window is compared at up to shapeComparePoints evenly spread
// samples; the stretches run in shapeStretchSteps steps from 1/MaxStretch
// to MaxStretch; a window needs shapeValidShare of its compared samples and
// an example of its selected samples; and a window's sd must reach
// shapeNoiseFloorSds smallest noise sds, so a flat trace matches nothing.
const (
	shapeExamplesKept  = 10
	shapeComparePoints = 100
	shapeStretchSteps  = 5
	shapeValidShare    = 0.8
	shapeNoiseFloorSds = 3.0
)

// ShapeExample is one shape the user labelled: its type, the signal it was
// in, its selected values (gaps filled, see fillGaps in diagnostics.go),
// and where it came from (file name and sample span).
type ShapeExample struct {
	Type   string    `json:"type"`
	Signal string    `json:"signal"`
	Values []float64 `json:"values"`
	Source string    `json:"source"`
	Start  int       `json:"start"`
	End    int       `json:"end"`
	Added  time.Time `json:"added"`
}

// ShapeModel is every labelled shape, oldest first, saved as
// shape_models.json in the data folder.
type ShapeModel struct {
	Examples []ShapeExample `json:"examples"`
}

// shapeModelFile is the model file's name in the data folder.
const shapeModelFile = "shape_models.json"

// loadShapeModel reads the model file; a missing or unreadable file gives
// an empty model.
func loadShapeModel(directory string) ShapeModel {
	var model ShapeModel
	if readJSONFile(filepath.Join(directory, shapeModelFile), &model) != nil {
		return ShapeModel{}
	}
	return model
}

// saveShapeModel writes the model file, creating the data folder if needed.
func saveShapeModel(directory string, model ShapeModel) error {
	return writeJSONFile(directory, shapeModelFile, model)
}

// typeNames are the model's type names in signal, sorted.
func (model ShapeModel) typeNames(signal string) []string {
	return sortedTypeNames(model.Examples, signal, func(example ShapeExample) (string, string) {
		return example.Signal, example.Type
	})
}

// typeCount is how many types the model has across both signals.
func (model ShapeModel) typeCount() int {
	return len(model.typeNames(eventSignalLight)) + len(model.typeNames(eventSignalS9705))
}

// newShapeExample is the example of type in signal from values[start:end)
// with its gaps filled; ok is false when fewer than shapeValidShare of the
// samples are valid or the shape is flat.
func newShapeExample(eventType, signal string, values []float64, start, end int, source string,
	added time.Time) (ShapeExample, bool) {
	start, end = max(start, 0), min(end, len(values))
	if end-start < 2 {
		return ShapeExample{}, false
	}
	valid := 0
	for _, value := range values[start:end] {
		if !math.IsNaN(value) {
			valid++
		}
	}
	if float64(valid) < shapeValidShare*float64(end-start) {
		return ShapeExample{}, false
	}
	filled := fillGaps(values[start:end])
	if _, spread := meanAndSpread(filled); spread == 0 {
		return ShapeExample{}, false
	}
	return ShapeExample{Type: eventType, Signal: signal, Values: filled, Source: source, Start: start, End: end,
		Added: added}, true
}

// resample is values read at count evenly spread positions from the first
// to the last, by linear interpolation.
func resample(values []float64, count int) []float64 {
	points := make([]float64, count)
	for index := range points {
		position := float64(index) * float64(len(values)-1) / float64(max(count-1, 1))
		lower := min(int(position), len(values)-1)
		upper := min(lower+1, len(values)-1)
		share := position - float64(lower)
		points[index] = values[lower] + share*(values[upper]-values[lower])
	}
	return points
}

// meanAndSpread are the mean and sd of values.
func meanAndSpread(values []float64) (mean, spread float64) {
	for _, value := range values {
		mean += value
	}
	mean /= float64(max(len(values), 1))
	squares := 0.0
	for _, value := range values {
		squares += (value - mean) * (value - mean)
	}
	return mean, math.Sqrt(squares / float64(max(len(values)-1, 1)))
}

// preparedShape is one example at one stretch, ready to compare: its type,
// the window length in samples, the window offsets compared and the
// template's values at them.
type preparedShape struct {
	eventType string
	length    int
	stretch   float64
	offsets   []int
	template  []float64
}

// shapeStretches are the stretches from 1/maxStretch to maxStretch in
// shapeStretchSteps geometric steps; just 1 for a maxStretch of 1 or less.
func shapeStretches(maxStretch float64) []float64 {
	if maxStretch <= 1 {
		return []float64{1}
	}
	stretches := make([]float64, shapeStretchSteps)
	for step := range stretches {
		stretches[step] = math.Pow(maxStretch, 2*float64(step)/float64(shapeStretchSteps-1)-1)
	}
	return stretches
}

// prepare is every comparison the detector makes in signal: each type's
// newest shapeExamplesKept examples at each stretch.
func (model ShapeModel) prepare(signal string, maxStretch float64) []preparedShape {
	prepared := []preparedShape{}
	kept := map[string]int{}
	for index := len(model.Examples) - 1; index >= 0; index-- {
		example := model.Examples[index]
		if example.Signal != signal || kept[example.Type] >= shapeExamplesKept || len(example.Values) < 2 {
			continue
		}
		kept[example.Type]++
		for _, stretch := range shapeStretches(maxStretch) {
			length := int(math.Round(float64(len(example.Values)) * stretch))
			if length < 2 {
				continue
			}
			count := min(length, shapeComparePoints)
			offsets := make([]int, count)
			for point := range offsets {
				offsets[point] = int(math.Round(float64(point) * float64(length-1) / float64(max(count-1, 1))))
			}
			prepared = append(prepared, preparedShape{eventType: example.Type, length: length, stretch: stretch,
				offsets: offsets, template: resample(example.Values, count)})
		}
	}
	return prepared
}

// correlation is the Pearson correlation of the window of values starting
// at start with the template, over the compared samples that are not NaN;
// ok is false with fewer than shapeValidShare of them valid or a window sd
// below minimumSpread.
func (shape preparedShape) correlation(values []float64, start int, minimumSpread float64) (float64, bool) {
	var count, sumWindow, sumTemplate, sumWindowSquares, sumTemplateSquares, sumProducts float64
	for point, offset := range shape.offsets {
		value := values[start+offset]
		if math.IsNaN(value) {
			continue
		}
		template := shape.template[point]
		count++
		sumWindow, sumTemplate = sumWindow+value, sumTemplate+template
		sumWindowSquares, sumTemplateSquares = sumWindowSquares+value*value, sumTemplateSquares+template*template
		sumProducts += value * template
	}
	if count < math.Max(3, shapeValidShare*float64(len(shape.offsets))) {
		return 0, false
	}
	windowVariance := sumWindowSquares - sumWindow*sumWindow/count
	templateVariance := sumTemplateSquares - sumTemplate*sumTemplate/count
	if windowVariance <= 0 || templateVariance <= 0 || math.Sqrt(windowVariance/(count-1)) < minimumSpread {
		return 0, false
	}
	return (sumProducts - sumWindow*sumTemplate/count) / math.Sqrt(windowVariance*templateVariance), true
}

// ShapeMatch is a window that matched a type: its samples [Start, End), its
// correlation and the stretch of the template.
type ShapeMatch struct {
	Type       string
	Start, End int
	Score      float64
	Stretch    float64
}

// ShapeDetector finds shapes in one signal as its samples become final,
// using past samples only. Each new sample ends one window per prepared
// shape; the best match so far is held as the candidate until half its
// length has passed without a better overlapping one, then it is found.
// Windows may not start before the end of the last shape found. next is
// the first sample not yet looked at.
type ShapeDetector struct {
	next      int
	lastEnd   int
	candidate ShapeMatch
	pending   bool
}

// Scan looks at samples up to final (exclusive) and returns the matches
// found, scoring windows against shapes from minCorrelation and a window sd
// of at least minimumSpread.
func (detector *ShapeDetector) Scan(values []float64, final int, shapes []preparedShape, minCorrelation,
	minimumSpread float64) []ShapeMatch {
	found := []ShapeMatch{}
	final = min(final, len(values))
	for ; detector.next < final; detector.next++ {
		end := detector.next + 1
		if detector.pending && end-detector.candidate.End >= (detector.candidate.End-detector.candidate.Start)/2 {
			found = append(found, detector.confirm())
		}
		for _, shape := range shapes {
			start := end - shape.length
			if start < detector.lastEnd || start < 0 {
				continue
			}
			score, ok := shape.correlation(values, start, minimumSpread)
			if !ok || score < minCorrelation {
				continue
			}
			if detector.pending && start >= detector.candidate.End {
				found = append(found, detector.confirm())
			}
			if !detector.pending || score > detector.candidate.Score {
				detector.candidate = ShapeMatch{Type: shape.eventType, Start: start, End: end, Score: score,
					Stretch: shape.stretch}
				detector.pending = true
			}
		}
	}
	return found
}

// Flush returns the held candidate as found, for the end of a whole trace.
func (detector *ShapeDetector) Flush() []ShapeMatch {
	if !detector.pending {
		return nil
	}
	return []ShapeMatch{detector.confirm()}
}

// confirm finds the candidate and blocks windows before its end.
func (detector *ShapeDetector) confirm() ShapeMatch {
	match := detector.candidate
	detector.lastEnd, detector.pending = match.End, false
	return match
}

// ShapeEvent is a shape found in a signal: its type, its samples
// [Start, End), its correlation and the template's stretch.
type ShapeEvent struct {
	Signal     string
	Type       string
	Start, End int
	Score      float64
	Stretch    float64
}

// newShapeEvent is the event of a match in signal, moved in time by shift
// (the S9705 trace trails its counts by half a gate).
func newShapeEvent(signal string, match ShapeMatch, shift float64) ShapeEvent {
	return ShapeEvent{Signal: signal, Type: match.Type, Start: int(math.Round(float64(match.Start) + shift)),
		End: int(math.Round(float64(match.End) + shift)), Score: match.Score, Stretch: match.Stretch}
}
