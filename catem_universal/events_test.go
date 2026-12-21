package main

import (
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// syntheticSteps is seconds of samples at noise sd around low, with a
// logistic step to each level in steps at its time (seconds) and tau
// (seconds).
type syntheticStep struct {
	level, atSeconds, tauSeconds float64
}

// syntheticTrace builds the trace with a fixed seed.
func syntheticTrace(seconds, low, noise float64, steps []syntheticStep) []float64 {
	random := rand.New(rand.NewPCG(7, 11))
	values := make([]float64, int(seconds*samplesPerSecond))
	for index := range values {
		level := low
		for _, step := range steps {
			level = sigmoidAt(float64(index), level, step.level, step.atSeconds*samplesPerSecond,
				step.tauSeconds*samplesPerSecond)
		}
		values[index] = level + random.NormFloat64()*noise
	}
	return values
}

// The fit recovers the levels, half-way point and tau of a noisy logistic.
func TestFitSigmoid(test *testing.T) {
	values := syntheticTrace(60, 100, 2, []syntheticStep{{300, 30, 2}})
	fit := fitSigmoid(values, 0, len(values))
	if !fit.OK || fit.RSquared < 0.99 {
		test.Fatalf("fit %+v", fit)
	}
	assertClose(test, "low", fit.Low, 100, 1)
	assertClose(test, "high", fit.High, 300, 1)
	assertClose(test, "mid", fit.Mid, 600, 3)
	assertClose(test, "tau", fit.Tau, 40, 4)
	assertClose(test, "rate", fit.RatePerSecond(), 200.0/(4*2), 2)
}

// A falling step fits with a positive tau and a negative step.
func TestFitSigmoidFalling(test *testing.T) {
	values := syntheticTrace(60, 500, 3, []syntheticStep{{200, 25, 1}})
	fit := fitSigmoid(values, 0, len(values))
	assertClose(test, "step", fit.Step(), -300, 3)
	assertClose(test, "mid", fit.Mid, 500, 3)
	if fit.Tau <= 0 || fit.RatePerSecond() >= 0 {
		test.Fatalf("fit %+v", fit)
	}
}

// eventTestParameters: 10 s plateau, 60 s longest change, 5 sd step.
var eventTestParameters = detectorParameters{plateau: 200, maxTransition: 1200, minStep: 5, noiseFloor: 1e-6}

// The detector finds a rise and a fall, each once, at the right places.
func TestDetectorFindsSteps(test *testing.T) {
	values := syntheticTrace(240, 100, 2, []syntheticStep{{300, 60, 2}, {150, 160, 4}})
	var detector EventDetector
	fits := detector.Scan(values, len(values), eventTestParameters)
	if len(fits) != 2 {
		test.Fatalf("found %d events: %+v", len(fits), fits)
	}
	assertClose(test, "first mid", fits[0].Mid, 1200, 10)
	assertClose(test, "second mid", fits[1].Mid, 3200, 10)
	if fits[0].Step() <= 0 || fits[1].Step() >= 0 {
		test.Fatalf("directions: %+v", fits)
	}
}

// Fed in pieces, as samples become final, the detector finds the same.
func TestDetectorIncremental(test *testing.T) {
	values := syntheticTrace(240, 100, 2, []syntheticStep{{300, 60, 2}, {150, 160, 4}})
	var detector EventDetector
	found := 0
	for final := 0; final <= len(values); final += 7 {
		found += len(detector.Scan(values, final, eventTestParameters))
	}
	found += len(detector.Scan(values, len(values), eventTestParameters))
	if found != 2 {
		test.Fatalf("found %d events", found)
	}
}

// A flat noisy trace, a slow drift and a step below the smallest step give
// no events.
func TestDetectorIgnoresNoise(test *testing.T) {
	flat := syntheticTrace(300, 100, 2, nil)
	small := syntheticTrace(300, 100, 2, []syntheticStep{{104, 100, 2}})
	drift := syntheticTrace(300, 100, 2, nil)
	for index := range drift {
		drift[index] += float64(index) * 0.001
	}
	for name, values := range map[string][]float64{"flat": flat, "small step": small, "drift": drift} {
		var detector EventDetector
		if fits := detector.Scan(values, len(values), eventTestParameters); len(fits) != 0 {
			test.Fatalf("%s: found %+v", name, fits)
		}
	}
}

// A change slower than the longest change allowed is not an event.
func TestDetectorIgnoresSlowChange(test *testing.T) {
	values := syntheticTrace(600, 100, 2, []syntheticStep{{300, 300, 30}})
	parameters := eventTestParameters
	parameters.maxTransition = 20 * samplesPerSecond
	var detector EventDetector
	if fits := detector.Scan(values, len(values), parameters); len(fits) != 0 {
		test.Fatalf("found %+v", fits)
	}
}

// exampleWith is an example of type in the light signal with features.
func exampleWith(eventType string, direction int, step, rate, cycleSeconds float64) EventExample {
	return EventExample{Type: eventType, Signal: eventSignalLight, Features: EventFeatures{Direction: direction,
		LogStep: math.Log(step), LogRate: math.Log(rate), CycleSeconds: cycleSeconds}}
}

// Classification picks the nearest type, and leaves far, opposite or
// other-signal events unclassified.
func TestClassify(test *testing.T) {
	model := EventModel{Examples: []EventExample{
		exampleWith("warm-up end", -1, 200, 20, 120),
		exampleWith("warm-up end", -1, 220, 25, 130),
		exampleWith("reaction start", 1, 1000, 300, 600),
	}}
	near := EventFeatures{Direction: -1, LogStep: math.Log(210), LogRate: math.Log(22), CycleSeconds: 125}
	if eventType, score := model.classify(eventSignalLight, near, 3); eventType != "warm-up end" || score > 1 {
		test.Fatalf("near: %s %v", eventType, score)
	}
	reaction := EventFeatures{Direction: 1, LogStep: math.Log(900), LogRate: math.Log(280), CycleSeconds: 610}
	if eventType, _ := model.classify(eventSignalLight, reaction, 3); eventType != "reaction start" {
		test.Fatalf("reaction: %s", eventType)
	}
	far := EventFeatures{Direction: -1, LogStep: math.Log(20000), LogRate: math.Log(5000), CycleSeconds: 2000}
	opposite := near
	opposite.Direction = 1
	for name, features := range map[string]EventFeatures{"far": far, "opposite": opposite} {
		if eventType, score := model.classify(eventSignalLight, features, 3); eventType != eventUnclassified ||
			!math.IsNaN(score) {
			test.Fatalf("%s: %s %v", name, eventType, score)
		}
	}
	if eventType, _ := model.classify(eventSignalS9705, near, 3); eventType != eventUnclassified {
		test.Fatalf("other signal: %s", eventType)
	}
}

// A type is judged by its newest eventExamplesKept examples only.
func TestModelKeepsNewest(test *testing.T) {
	model := EventModel{}
	for range 10 {
		model.Examples = append(model.Examples, exampleWith("step", 1, 1e6, 1e6, 5000))
	}
	for range eventExamplesKept {
		model.Examples = append(model.Examples, exampleWith("step", 1, 100, 10, 60))
	}
	stats := model.statsFor(eventSignalLight, "step")
	if stats.exampleCount != eventExamplesKept {
		test.Fatalf("%d examples used", stats.exampleCount)
	}
	assertClose(test, "mean log step", stats.mean[0], math.Log(100), 1e-9)
	assertClose(test, "time spread floor", stats.spread[2], eventFeatureFloors[2], 1e-9)
}

// The model file round-trips, and a missing file is an empty model.
func TestEventModelFile(test *testing.T) {
	directory := test.TempDir()
	if len(loadEventModel(directory).Examples) != 0 {
		test.Fatal("missing file gave examples")
	}
	model := EventModel{Examples: []EventExample{exampleWith("a", 1, 10, 2, 30)}}
	model.Examples[0].Source, model.Examples[0].Start, model.Examples[0].End = "raw_x.csv", 100, 400
	if err := saveEventModel(directory, model); err != nil {
		test.Fatal(err)
	}
	loaded := loadEventModel(directory)
	if len(loaded.Examples) != 1 || loaded.Examples[0].Source != "raw_x.csv" || loaded.Examples[0].End != 400 ||
		loaded.Examples[0].Features != model.Examples[0].Features {
		test.Fatalf("loaded %+v", loaded)
	}
}

// Events and cycle marks written to the raw file are read back with it.
func TestEventCommentsRoundTrip(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory, "events"); err != nil {
		test.Fatal(err)
	}
	session.MarkCycle(true, "")
	for sample := uint64(0); sample < 100; sample++ {
		session.AddSample(sample, 1000, "-")
	}
	session.AddEvent(DetectedEvent{Signal: eventSignalLight, Type: "warm-up, end", Start: 10, Mid: 20, End: 30,
		From: 100.5, To: 250.25, RatePerSecond: 12.5, Score: 0.75})
	session.AddEvent(DetectedEvent{Signal: eventSignalS9705, Type: eventUnclassified, Start: 40, Mid: 50, End: 60,
		From: 5, To: 4, RatePerSecond: -0.1, Score: math.NaN()})
	session.MarkCycle(false, "hold complete")
	session.Stop()

	path := filepath.Join(directory, session.RawName)
	content, err := os.ReadFile(path)
	if err != nil {
		test.Fatal(err)
	}
	for _, want := range []string{"# cycle,start,0\n", `# event,light,"warm-up, end",10,20,30,100.5000,250.2500,12.5,0.750`,
		"# cycle,end,100,"} {
		if !strings.Contains(string(content), want) {
			test.Fatalf("raw file lacks %q:\n%s", want, content)
		}
	}
	file, err := os.Open(path)
	if err != nil {
		test.Fatal(err)
	}
	defer file.Close()
	opened, err := readRawTrace(file, path)
	if err != nil {
		test.Fatal(err)
	}
	if len(opened.Events) != 2 || len(opened.CycleStarts) != 1 || opened.CycleStarts[0] != 0 {
		test.Fatalf("events %+v, cycle starts %v", opened.Events, opened.CycleStarts)
	}
	first, second := opened.Events[0], opened.Events[1]
	if first.Type != "warm-up, end" || first.Mid != 20 || first.To != 250.25 || first.Score != 0.75 {
		test.Fatalf("first %+v", first)
	}
	if second.Signal != eventSignalS9705 || second.Type != eventUnclassified || !math.IsNaN(second.Score) ||
		second.RatePerSecond != -0.1 {
		test.Fatalf("second %+v", second)
	}
}

// The latest cycle start at or before a sample is its time base.
func TestCycleStartBefore(test *testing.T) {
	session := Session{CycleStarts: []int{100, 500}}
	for index, want := range map[int]int{50: 0, 100: 100, 499: 100, 900: 500} {
		if got := session.CycleStartBefore(index); got != want {
			test.Fatalf("before %d: %d, want %d", index, got, want)
		}
	}
}
