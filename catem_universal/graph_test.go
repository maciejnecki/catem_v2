package main

import (
	"testing"
	"time"
)

// graphDataOf shows values as the processed signal only.
func graphDataOf(values []float64, span float64) GraphData {
	return GraphData{Raw: values, Processed: values, SpanSeconds: span, ShowProcessed: true}
}

// assertRange fails when the graph's y range is not low .. high.
func assertRange(test *testing.T, label string, graph *Graph, low, high float64) {
	test.Helper()
	assertClose(test, label+" low", graph.yLow, low, 1e-9)
	assertClose(test, label+" high", graph.yHigh, high, 1e-9)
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
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	assertFitted(test, "first fit", graph, 100, 200)

	graph.updateValueRange(start.Add(time.Second), graphDataOf([]float64{110, 210}, 60), 0, 2)
	assertFitted(test, "inside, held", graph, 100, 200)

	graph.updateValueRange(start.Add(2*time.Second), graphDataOf([]float64{150, 300}, 60), 0, 2)
	assertFitted(test, "overflow refit", graph, 150, 300)
}

// A change of span refits even when the data stays inside.
func TestDynamicRefitsOnViewChange(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	graph.updateValueRange(start, graphDataOf([]float64{120, 190}, 60), 0, 2)
	assertFitted(test, "same view, held", graph, 100, 200)
	graph.updateValueRange(start, graphDataOf([]float64{120, 190}, 120), 0, 2)
	assertFitted(test, "new span, refit", graph, 120, 190)
}

// Data using under half of the height is fitted again only after 2 s of it.
func TestDynamicShrinksAfterUnderuse(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRange(start, graphDataOf([]float64{0, 1000}, 60), 0, 2)
	thin := graphDataOf([]float64{500, 510}, 60)
	graph.updateValueRange(start.Add(time.Second), thin, 0, 2)
	graph.updateValueRange(start.Add(2900*time.Millisecond), thin, 0, 2)
	assertFitted(test, "1.9 s under-used, held", graph, 0, 1000)
	graph.updateValueRange(start.Add(3*time.Second), thin, 0, 2)
	assertFitted(test, "2 s under-used, refit", graph, 500, 510)
}

// Frozen ignores overflow; Fit fits tightly once and then freezes.
func TestFrozenAndFit(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	graph.FreezeY()
	graph.updateValueRange(start, graphDataOf([]float64{100, 5000}, 60), 0, 2)
	assertFitted(test, "frozen", graph, 100, 200)
	graph.FitY()
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	assertRange(test, "fit", graph, 92, 208)
	if !graph.YFrozen {
		test.Fatal("Fit did not freeze")
	}
	graph.DynamicY()
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	assertFitted(test, "back to dynamic", graph, 100, 200)
}
