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

// The dynamic axis fits once with 25 % headroom and holds while the data stays inside.
func TestDynamicHoldsUntilOverflow(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	values := []float64{100, 200}
	graph.updateValueRange(start, graphDataOf(values, 60), 0, 2)
	assertRange(test, "first fit", graph, 75, 225)

	values = []float64{150, 210}
	graph.updateValueRange(start.Add(time.Second), graphDataOf(values, 60), 0, 2)
	assertRange(test, "inside, held", graph, 75, 225)

	values = []float64{150, 300}
	graph.updateValueRange(start.Add(2*time.Second), graphDataOf(values, 60), 0, 2)
	assertRange(test, "overflow refit", graph, 112.5, 337.5)
}

// A change of span refits even when the data stays inside.
func TestDynamicRefitsOnViewChange(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	graph.updateValueRange(start, graphDataOf([]float64{120, 180}, 60), 0, 2)
	assertRange(test, "same view, held", graph, 75, 225)
	graph.updateValueRange(start, graphDataOf([]float64{120, 180}, 120), 0, 2)
	assertRange(test, "new span, refit", graph, 105, 195)
}

// Data using under a quarter of the height is tightened only after 10 s of it.
func TestDynamicShrinksAfterUnderuse(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRange(start, graphDataOf([]float64{0, 1000}, 60), 0, 2)
	thin := graphDataOf([]float64{500, 510}, 60)
	graph.updateValueRange(start.Add(time.Second), thin, 0, 2)
	graph.updateValueRange(start.Add(10*time.Second), thin, 0, 2)
	assertRange(test, "9 s under-used, held", graph, -250, 1250)
	graph.updateValueRange(start.Add(11*time.Second), thin, 0, 2)
	assertRange(test, "10 s under-used, refit", graph, 497.5, 512.5)
}

// Frozen ignores overflow; Fit fits tightly once and then freezes.
func TestFrozenAndFit(test *testing.T) {
	graph := &Graph{Follow: true}
	start := time.Now()
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	graph.FreezeY()
	graph.updateValueRange(start, graphDataOf([]float64{100, 5000}, 60), 0, 2)
	assertRange(test, "frozen", graph, 75, 225)
	graph.FitY()
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	assertRange(test, "fit", graph, 92, 208)
	if !graph.YFrozen {
		test.Fatal("Fit did not freeze")
	}
	graph.DynamicY()
	graph.updateValueRange(start, graphDataOf([]float64{100, 200}, 60), 0, 2)
	assertRange(test, "back to dynamic", graph, 75, 225)
}
