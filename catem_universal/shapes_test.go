package main

import (
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bumpShape is a rise, dip and recovery over length samples: an arbitrary
// form no single sigmoid fits.
func bumpShape(length int) []float64 {
	values := make([]float64, length)
	for index := range values {
		phase := float64(index) / float64(length-1)
		values[index] = math.Sin(math.Pi*phase) - 0.6*math.Sin(3*math.Pi*phase)
	}
	return values
}

// placedBump is a bump of length samples at sample start, scaled by size.
type placedBump struct {
	start, length int
	size          float64
}

// syntheticShapeTrace is seconds of noise of sd noise around baseline,
// with each bump added, from a fixed seed.
func syntheticShapeTrace(seconds, baseline, noise float64, bumps []placedBump) []float64 {
	random := rand.New(rand.NewPCG(3, 5))
	values := make([]float64, int(seconds*samplesPerSecond))
	for index := range values {
		values[index] = baseline + random.NormFloat64()*noise
	}
	for _, bump := range bumps {
		for offset, value := range bumpShape(bump.length) {
			values[bump.start+offset] += bump.size * value
		}
	}
	return values
}

// shapeTestModel has one bump example of 20 s in the light signal.
func shapeTestModel() ShapeModel {
	example, _ := newShapeExample("bump", eventSignalLight, bumpShape(400), 0, 400, "test", time.Now())
	return ShapeModel{Examples: []ShapeExample{example}}
}

// The detector finds a bump at another size and baseline, and one 1.3
// times longer, each once and at its place, but nothing in plain noise.
func TestShapeDetectorFindsBumps(test *testing.T) {
	values := syntheticShapeTrace(300, 500, 2, []placedBump{{1000, 400, 60}, {3000, 520, 25}})
	shapes := shapeTestModel().prepare(eventSignalLight, 1.5)
	var detector ShapeDetector
	matches := detector.Scan(values, len(values), shapes, 0.9, 1e-6)
	matches = append(matches, detector.Flush()...)
	if len(matches) != 2 {
		test.Fatalf("found %d shapes: %+v", len(matches), matches)
	}
	assertClose(test, "first start", float64(matches[0].Start), 1000, 30)
	assertClose(test, "second start", float64(matches[1].Start), 3000, 40)
	assertClose(test, "second length", float64(matches[1].End-matches[1].Start), 520, 60)

	noise := syntheticShapeTrace(300, 500, 2, nil)
	var quiet ShapeDetector
	if found := append(quiet.Scan(noise, len(noise), shapes, 0.9, 1e-6), quiet.Flush()...); len(found) != 0 {
		test.Fatalf("noise gave %+v", found)
	}
}

// Fed in pieces, as samples become final, the detector finds the same.
func TestShapeDetectorIncremental(test *testing.T) {
	values := syntheticShapeTrace(300, 500, 2, []placedBump{{1000, 400, 60}, {3000, 400, 25}})
	shapes := shapeTestModel().prepare(eventSignalLight, 1.5)
	var whole, pieces ShapeDetector
	want := append(whole.Scan(values, len(values), shapes, 0.9, 1e-6), whole.Flush()...)
	got := []ShapeMatch{}
	for final := 0; final <= len(values); final += 37 {
		got = append(got, pieces.Scan(values, final, shapes, 0.9, 1e-6)...)
	}
	got = append(got, pieces.Scan(values, len(values), shapes, 0.9, 1e-6)...)
	got = append(got, pieces.Flush()...)
	if len(got) != len(want) {
		test.Fatalf("pieces %+v, whole %+v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			test.Fatalf("pieces %+v, whole %+v", got, want)
		}
	}
}

// An upside-down bump correlates negatively and is not the trained shape.
func TestShapeDetectorIgnoresInverted(test *testing.T) {
	values := syntheticShapeTrace(120, 500, 2, []placedBump{{800, 400, -60}})
	var detector ShapeDetector
	shapes := shapeTestModel().prepare(eventSignalLight, 1.5)
	if found := append(detector.Scan(values, len(values), shapes, 0.9, 1e-6), detector.Flush()...); len(found) != 0 {
		test.Fatalf("inverted gave %+v", found)
	}
}

// A selection with too many gaps, or a flat one, is no example; a few gaps
// are filled.
func TestNewShapeExample(test *testing.T) {
	nan := math.NaN()
	if _, ok := newShapeExample("a", eventSignalLight, []float64{1, nan, nan, nan, 5}, 0, 5, "", time.Now()); ok {
		test.Fatal("gappy selection accepted")
	}
	if _, ok := newShapeExample("a", eventSignalLight, []float64{3, 3, 3, 3}, 0, 4, "", time.Now()); ok {
		test.Fatal("flat selection accepted")
	}
	values := []float64{0, 1, 2, 3, nan, 5, 6, 7, 8, 9}
	example, ok := newShapeExample("a", eventSignalLight, values, 0, len(values), "", time.Now())
	if !ok || example.Values[4] != 4 {
		test.Fatalf("example %+v", example)
	}
}

// The shape model file round-trips, and a missing file is an empty model.
func TestShapeModelFile(test *testing.T) {
	directory := test.TempDir()
	if len(loadShapeModel(directory).Examples) != 0 {
		test.Fatal("missing file gave examples")
	}
	model := shapeTestModel()
	if err := saveShapeModel(directory, model); err != nil {
		test.Fatal(err)
	}
	loaded := loadShapeModel(directory)
	if len(loaded.Examples) != 1 || len(loaded.Examples[0].Values) != 400 || loaded.Examples[0].Type != "bump" {
		test.Fatalf("loaded %+v", loaded)
	}
}

// Shapes written to the raw file are read back with it.
func TestShapeCommentsRoundTrip(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory, "shapes"); err != nil {
		test.Fatal(err)
	}
	for sample := uint64(0); sample < 100; sample++ {
		session.AddSample(sample, 1000, "-")
	}
	session.AddShapeEvent(ShapeEvent{Signal: eventSignalS9705, Type: "dip, double", Start: 10, End: 60, Score: 0.95,
		Stretch: 1.25})
	session.Stop()

	path := filepath.Join(directory, session.RawName)
	content, err := os.ReadFile(path)
	if err != nil {
		test.Fatal(err)
	}
	if want := `# shape,s9705,"dip, double",10,60,0.9500,1.250`; !strings.Contains(string(content), want) {
		test.Fatalf("raw file lacks %q:\n%s", want, content)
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
	if len(opened.ShapeEvents) != 1 || opened.ShapeEvents[0] != session.ShapeEvents[0] {
		test.Fatalf("shapes %+v", opened.ShapeEvents)
	}
}

// A config file round-trips through backup and parse; another JSON file is
// refused.
func TestDetectorConfigFile(test *testing.T) {
	directory := test.TempDir()
	settings := defaultSettings()
	settings.Shapes.MinCorrelation = 0.97
	eventModel := EventModel{Examples: []EventExample{exampleWith("rise", 1, 10, 2, 30)}}
	config := newDetectorConfig(settings, eventModel, shapeTestModel(), time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC))
	path, err := backupDetectorConfig(directory, config)
	if err != nil {
		test.Fatal(err)
	}
	if filepath.Base(path) != "catem_detector_config_20261221-100000.json" {
		test.Fatalf("backup name %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		test.Fatal(err)
	}
	parsed, err := parseDetectorConfig(data)
	if err != nil {
		test.Fatal(err)
	}
	if parsed.ShapeSettings.MinCorrelation != 0.97 || len(parsed.EventModel.Examples) != 1 ||
		len(parsed.ShapeModel.Examples) != 1 || len(parsed.ShapeModel.Examples[0].Values) != 400 {
		test.Fatalf("parsed %+v", parsed)
	}
	if _, err := parseDetectorConfig([]byte(`{"examples": []}`)); err == nil {
		test.Fatal("another JSON file accepted")
	}
}

// Merging adds only new examples and keeps them oldest first.
func TestMergeDetectorModels(test *testing.T) {
	early, late := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	kept := exampleWith("rise", 1, 10, 2, 30)
	kept.Added = late
	incoming := exampleWith("fall", -1, 10, 2, 30)
	incoming.Added = early
	current := EventModel{Examples: []EventExample{kept}}
	config := DetectorConfig{EventModel: EventModel{Examples: []EventExample{kept, incoming}},
		ShapeModel: shapeTestModel()}
	merged, shapes := mergeDetectorModels(current, ShapeModel{}, config)
	if len(merged.Examples) != 2 || merged.Examples[0].Type != "fall" || merged.Examples[1].Type != "rise" {
		test.Fatalf("merged %+v", merged.Examples)
	}
	if len(shapes.Examples) != 1 {
		test.Fatalf("shapes %+v", shapes.Examples)
	}
	again, _ := mergeDetectorModels(merged, shapes, config)
	if len(again.Examples) != 2 {
		test.Fatalf("merged twice %+v", again.Examples)
	}
}
