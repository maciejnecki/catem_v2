package main

import (
	"testing"
	"time"
)

// graphDataOf shows values as the processed signal only.
func graphDataOf(values []float64, span float64) GraphData {
	return GraphData{Raw: values, Processed: values, SpanSeconds: span, ShowProcessed: true, ShowDetector: true}
}

// assertRange fails when the graph's y range is not low .. high.
func assertRange(test *testing.T, label string, graph *Graph, low, high float64) {
	test.Helper()
	assertClose(test, label+" low", graph.values.low, low, 1e-9)
	assertClose(test, label+" high", graph.values.high, high, 1e-9)
}

// fitted is the dynamic fit of low .. high: the data fills 70 % of the height.
func fitted(low, high float64) (float64, float64) {
	padding := (high - low) * dynamicHeadroom
	return low - padding, high + padding
}

// assertFitted fails when the graph's y range is not the dynamic fit of low .. high.
func assertFitted(test *testing.T, label string, graph *Graph, low, high float64) {
	test.Helper()
	fittedLow, fittedHigh := fitted(low, high)
	assertRange(test, label, graph, fittedLow, fittedHigh)
}

// A dynamic fit makes the data fill 70 % of the height.
func TestDynamicFillShare(test *testing.T) {
	low, high := fitted(100, 200)
	assertClose(test, "fill share", 100/(high-low), 0.70, 1e-9)
}

// The dynamic axis fits once and holds while the data stays inside.
func TestDynamicHoldsUntilOverflow(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRanges(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	assertFitted(test, "first fit", graph, 100, 200)

	graph.updateValueRanges(start.Add(time.Second), graphDataOf([]float64{110, 210}, 60), 0, 2)
	assertFitted(test, "inside, held", graph, 100, 200)

	graph.updateValueRanges(start.Add(2*time.Second), graphDataOf([]float64{150, 300}, 60), 0, 2)
	assertFitted(test, "overflow refit", graph, 150, 300)
}

// A change of span refits even when the data stays inside.
func TestDynamicRefitsOnViewChange(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRanges(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	graph.updateValueRanges(start, graphDataOf([]float64{120, 190}, 60), 0, 2)
	assertFitted(test, "same view, held", graph, 100, 200)
	graph.updateValueRanges(start, graphDataOf([]float64{120, 190}, 120), 0, 2)
	assertFitted(test, "new span, refit", graph, 120, 190)
}

// Data using under half of the height is fitted again only after 2 s of it.
func TestDynamicShrinksAfterUnderuse(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRanges(start, graphDataOf([]float64{0, 1000}, 60), 0, 2)
	thin := graphDataOf([]float64{500, 510}, 60)
	graph.updateValueRanges(start.Add(time.Second), thin, 0, 2)
	graph.updateValueRanges(start.Add(2900*time.Millisecond), thin, 0, 2)
	assertFitted(test, "1.9 s under-used, held", graph, 0, 1000)
	graph.updateValueRanges(start.Add(3*time.Second), thin, 0, 2)
	assertFitted(test, "2 s under-used, refit", graph, 500, 510)
}

// Frozen ignores overflow; Fit fits tightly once and then freezes.
func TestFrozenAndFit(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRanges(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	graph.FreezeY()
	graph.updateValueRanges(start, graphDataOf([]float64{100, 5000}, 60), 0, 2)
	assertFitted(test, "frozen", graph, 100, 200)
	graph.FitY()
	graph.updateValueRanges(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	assertRange(test, "fit", graph, 92, 208)
	if !graph.YFrozen {
		test.Fatal("Fit did not freeze")
	}
	graph.DynamicY()
	graph.updateValueRanges(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	assertFitted(test, "back to dynamic", graph, 100, 200)
}

// The S9705's Hz axis follows the one y mode: Fit fits it with the fA axis
// and both then hold through a zoom; dynamic fits it with headroom; with the
// light detector hidden only the Hz axis is updated.
func TestHzAxisFollowsYMode(test *testing.T) {
	start := time.Now()
	data := graphDataOf([]float64{100, 200, 150}, 60)
	data.S9705Hz, data.HasS9705, data.ShowS9705 = []float64{30000, 31000, 30500}, true, true

	var graph Graph
	graph.FitY()
	graph.updateValueRanges(start, data, 0, 3)
	hzLow, hzHigh := graph.hz.low, graph.hz.high
	fittedLow, fittedHigh := paddedRange(30000, 31000, true, fitButtonHeadroom)
	assertClose(test, "fit hz low", hzLow, fittedLow, 1e-9)
	assertClose(test, "fit hz high", hzHigh, fittedHigh, 1e-9)

	// A zoom (another time view) changes neither axis while frozen
	graph.Follow, graph.viewStart, graph.viewEnd = false, 0, 0.1
	graph.updateValueRanges(start.Add(time.Second), data, 1, 2)
	if graph.hz.low != hzLow || graph.hz.high != hzHigh || !graph.YFrozen {
		test.Fatalf("hz axis moved while frozen: %v .. %v", graph.hz.low, graph.hz.high)
	}

	// Dynamic: fitted with the dynamic headroom
	graph.DynamicY()
	graph.updateValueRanges(start.Add(2*time.Second), data, 0, 3)
	dynamicLow, dynamicHigh := fitted(30000, 31000)
	assertClose(test, "dynamic hz low", graph.hz.low, dynamicLow, 1e-9)
	assertClose(test, "dynamic hz high", graph.hz.high, dynamicHigh, 1e-9)

	// Light detector hidden: the fA axis is left alone
	valuesLow := graph.values.low
	data.ShowDetector = false
	data.Processed = []float64{5000, 6000, 7000}
	graph.RefitY()
	graph.updateValueRanges(start.Add(3*time.Second), data, 0, 3)
	if graph.values.low != valuesLow {
		test.Fatal("the fA axis was refitted while the light detector is hidden")
	}
}
