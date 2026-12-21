package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// Graph colours.
var (
	colourBackground      = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	colourGrid            = color.NRGBA{R: 232, G: 234, B: 238, A: 255}
	colourAxisText        = color.NRGBA{R: 96, G: 104, B: 116, A: 255}
	colourBorder          = color.NRGBA{R: 200, G: 204, B: 212, A: 255}
	colourRaw             = color.NRGBA{R: 150, G: 160, B: 175, A: 170}
	colourProcessed       = color.NRGBA{R: 26, G: 86, B: 190, A: 255}
	colourBaseline        = color.NRGBA{R: 40, G: 150, B: 90, A: 200}
	colourRejected        = color.NRGBA{R: 214, G: 60, B: 60, A: 230}
	colourTimedBand       = color.NRGBA{R: 242, G: 177, B: 52, A: 45}
	colourTimedLine       = color.NRGBA{R: 200, G: 120, B: 0, A: 255}
	colourProvisional     = color.NRGBA{R: 120, G: 130, B: 145, A: 22}
	colourCursor          = color.NRGBA{R: 60, G: 66, B: 80, A: 140}
	colourReadoutBack     = color.NRGBA{R: 255, G: 255, B: 255, A: 235}
	colourFlag            = color.NRGBA{R: 130, G: 60, B: 170, A: 255}
	colourS9705           = color.NRGBA{R: 0, G: 145, B: 155, A: 255}
	colourEventLight      = color.NRGBA{R: 26, G: 86, B: 190, A: 40}
	colourEventS9705      = color.NRGBA{R: 0, G: 145, B: 155, A: 40}
	colourSelection       = color.NRGBA{R: 130, G: 60, B: 170, A: 45}
	colourShapeFill       = color.NRGBA{R: 225, G: 120, B: 0, A: 40}
	colourShapeText       = color.NRGBA{R: 180, G: 90, B: 0, A: 255}
	colourDetectorDerived = color.NRGBA{R: 200, G: 50, B: 140, A: 255}
	colourS9705Derived    = color.NRGBA{R: 110, G: 140, B: 0, A: 255}
	colourLEDRed          = color.NRGBA{R: 200, G: 40, B: 40, A: 255}
	colourLEDBlue         = color.NRGBA{R: 40, G: 90, B: 210, A: 255}
)

// GraphData is what the graph draws; every series is indexed by session sample.
// EventSpans are the sigmoid events and shapes, each drawn with its sensor.
// S9705Hz is the S9705 frequency (HasS9705: it has values); ShowDetector and
// ShowS9705 turn each sensor's drawing on or off as a whole. DetectorDerived
// and S9705Derived are their Processed traces (in DetectorUnit and S9705Unit),
// each on its own axis. Processed (with ShowProcessed) is the Filtered trace
// on screen, not the Processed one (see the naming note in derived.go).
type GraphData struct {
	Raw                 []float64
	Kept                []float64
	Processed           []float64
	Baseline            []float64
	Rejected            []bool
	Timed               []TimedResult
	Pending             *TimedResult
	Flags               []UserFlag
	ProvisionalFrom     int
	SpanSeconds         float64
	ShowRaw             bool
	ShowRejected        bool
	ShowProcessed       bool
	ShowBaseline        bool
	ShowTimed           bool
	ShowMinMax          bool
	S9705Hz             []float64
	HasS9705            bool
	ShowDetector        bool
	ShowS9705           bool
	DetectorDerived     []float64
	S9705Derived        []float64
	ShowDetectorDerived bool
	ShowS9705Derived    bool
	DetectorUnit        string
	S9705Unit           string
	LEDSpans            []LEDSpan
	ShowLEDs            bool
	EventSpans          []eventSpan
}

// Graph is the zoomable, pannable time plot. While Follow is set it shows the
// newest SpanSeconds; scrolling or dragging freezes the view until Follow is
// set again. Its two value axes, fA (values) and the S9705's Hz (hz), follow
// one y mode: dynamic (each fitted with headroom and held, see
// dynamicAxis.update) or frozen; Shift+wheel and Shift+drag adjust the fA
// axis by hand, Shift+Cmd+wheel (Ctrl on Windows) the Hz axis, and each
// freezes both. The Processed trace axes (detectorDerived, s9705Derived)
// follow the same y mode but have no manual adjustment. With SelectEnabled
// (training mode), Alt+drag selects a time span, Selection in seconds, in
// either order; HasSelection is false until one is made.
type Graph struct {
	Follow          bool
	YFrozen         bool
	viewStart       float64
	viewEnd         float64
	values          dynamicAxis
	hz              dynamicAxis
	detectorDerived dynamicAxis
	s9705Derived    dynamicAxis
	fitRequested    bool
	dragging        bool
	dragValue       bool
	dragX           float32
	dragY           float32
	hovering        bool
	hoverX          float32
	hoverY          float32
	SelectEnabled   bool
	Selection       [2]float64
	HasSelection    bool
	selecting       bool
}

// viewKey identifies the time view the user chose: following with a span,
// or a fixed window. A change of it refits a dynamic y axis.
type viewKey struct {
	follow     bool
	span       float64
	start, end float64
}

// Dynamic y axis: a fit makes the data fill dynamicFillShare of the height
// (dynamicHeadroom is the matching headroom on each side, as a fraction of
// the data span); data using less than underusedShare of the height for
// underusedTime is fitted again.
const (
	dynamicFillShare  = 0.70
	dynamicHeadroom   = (1 - dynamicFillShare) / 2 / dynamicFillShare
	fitButtonHeadroom = 0.08
	underusedShare    = 0.5
	underusedTime     = 2 * time.Second
)

// dynamicAxis is one value axis: its range low .. high and what decides a
// dynamic refit (see update).
type dynamicAxis struct {
	low, high     float64
	refitNeeded   bool
	lastView      viewKey
	underusedFrom time.Time
}

// update sets the axis for the visible data low .. high (found: there is
// some). fit: fitted once with the Fit button's headroom. frozen: unchanged
// once it has a range. Dynamic: fitted with headroom and then held; refitted
// when the visible data overflows it, when the data has used less than
// underusedShare of the height for underusedTime, and when the time view
// changes (span, time zoom or pan, back to live).
func (axis *dynamicAxis) update(now time.Time, low, high float64, found bool, view viewKey, fit, frozen bool) {
	if fit {
		axis.low, axis.high = paddedRange(low, high, found, fitButtonHeadroom)
		return
	}
	if frozen && axis.high > axis.low {
		return
	}
	refit := axis.refitNeeded || axis.high <= axis.low || view != axis.lastView
	axis.lastView = view
	if found && (low < axis.low || high > axis.high) {
		refit = true
	}

	// Under-use counts only while it lasts without a break
	if found && high-low < underusedShare*(axis.high-axis.low) {
		if axis.underusedFrom.IsZero() {
			axis.underusedFrom = now
		} else if now.Sub(axis.underusedFrom) >= underusedTime {
			refit = true
		}
	} else {
		axis.underusedFrom = time.Time{}
	}

	if refit {
		axis.low, axis.high = paddedRange(low, high, found, dynamicHeadroom)
		axis.refitNeeded, axis.underusedFrom = false, time.Time{}
	}
}

// RefitY makes every dynamic axis fit afresh at the next frame.
func (graph *Graph) RefitY() {
	graph.values.refitNeeded, graph.hz.refitNeeded = true, true
	graph.detectorDerived.refitNeeded, graph.s9705Derived.refitNeeded = true, true
}

// FreezeY holds the y range now on screen.
func (graph *Graph) FreezeY() {
	graph.YFrozen = true
}

// DynamicY returns to the dynamic y axis, starting with a fresh fit.
func (graph *Graph) DynamicY() {
	graph.YFrozen = false
	graph.fitRequested = false
	graph.RefitY()
}

// FitY fits the y axis once to the visible data at the next frame, then
// holds that range.
func (graph *Graph) FitY() {
	graph.fitRequested = true
}

// YHeld reports whether the y range is frozen or about to be.
func (graph *Graph) YHeld() bool {
	return graph.YFrozen || graph.fitRequested
}

// plotArea is the pixel rectangle of the data inside the axes, with the
// visible time and value ranges.
type plotArea struct {
	rect                image.Rectangle
	timeStart, timeEnd  float64
	valueLow, valueHigh float64
}

// x converts seconds to a pixel column.
func (area plotArea) x(seconds float64) float32 {
	fraction := (seconds - area.timeStart) / (area.timeEnd - area.timeStart)
	return float32(area.rect.Min.X) + float32(fraction)*float32(area.rect.Dx())
}

// y converts fA to a pixel row.
func (area plotArea) y(value float64) float32 {
	return float32(area.yPrecise(value))
}

// yPrecise converts fA to a pixel row in float64, for values far off scale.
func (area plotArea) yPrecise(value float64) float64 {
	fraction := (value - area.valueLow) / (area.valueHigh - area.valueLow)
	return float64(area.rect.Max.Y) - fraction*float64(area.rect.Dy())
}

// rowVisible reports whether a pixel row is inside the plot.
func (area plotArea) rowVisible(row float64) bool {
	return row >= float64(area.rect.Min.Y) && row <= float64(area.rect.Max.Y)
}

// valueAt converts a pixel row to fA.
func (area plotArea) valueAt(y float32) float64 {
	fraction := float64(float32(area.rect.Max.Y)-y) / float64(area.rect.Dy())
	return area.valueLow + fraction*(area.valueHigh-area.valueLow)
}

// secondsAt converts a pixel column to seconds.
func (area plotArea) secondsAt(x float32) float64 {
	fraction := float64(x-float32(area.rect.Min.X)) / float64(area.rect.Dx())
	return area.timeStart + fraction*(area.timeEnd-area.timeStart)
}

// Layout handles the mouse and draws the graph into the whole space given:
// the light detector in fA on the left axis, the S9705 in Hz on the right
// axis, both following the y mode, either one hidden by its toggle.
func (graph *Graph) Layout(gtx layout.Context, theme *material.Theme, data GraphData) layout.Dimensions {
	size := gtx.Constraints.Max
	showHz := data.ShowS9705 && data.HasS9705
	rightMargin := gtx.Dp(18)
	if showHz {
		rightMargin = gtx.Dp(76)
	}
	area := plotArea{rect: image.Rect(gtx.Dp(84), gtx.Dp(14), size.X-rightMargin, size.Y-gtx.Dp(34))}
	if area.rect.Dx() < 20 || area.rect.Dy() < 20 {
		return layout.Dimensions{Size: size}
	}
	totalSeconds := float64(len(data.Raw)) / samplesPerSecond
	graph.updateTimeRange(totalSeconds, data.SpanSeconds)
	area.timeStart, area.timeEnd = graph.viewStart, graph.viewEnd
	area.valueLow, area.valueHigh = graph.values.low, graph.values.high
	graph.handlePointer(gtx, area, totalSeconds)
	area.timeStart, area.timeEnd = graph.viewStart, graph.viewEnd

	// Visible samples and the y ranges for them
	first, last := graph.VisibleRange(len(data.Raw))
	graph.updateValueRanges(gtx.Now, data, first, last)
	area.valueLow, area.valueHigh = graph.values.low, graph.values.high
	hzArea := area
	hzArea.valueLow, hzArea.valueHigh = graph.hz.low, graph.hz.high
	detectorDerivedArea := area
	detectorDerivedArea.valueLow, detectorDerivedArea.valueHigh = graph.detectorDerived.low, graph.detectorDerived.high
	s9705DerivedArea := area
	s9705DerivedArea.valueLow, s9705DerivedArea.valueHigh = graph.s9705Derived.low, graph.s9705Derived.high
	showDetectorDerived := data.ShowDetector && data.ShowDetectorDerived
	showS9705Derived := showHz && data.ShowS9705Derived

	paint.FillShape(gtx.Ops, colourBackground, clip.Rect{Max: size}.Op())
	graph.drawGrid(gtx, theme, area, data.ShowDetector)
	if showHz {
		drawHzAxis(gtx, theme, hzArea, !data.ShowDetector)
	}
	if showDetectorDerived {
		drawDerivedAxis(gtx, theme, detectorDerivedArea, data.DetectorUnit, colourDetectorDerived, false)
	}
	if showS9705Derived {
		drawDerivedAxis(gtx, theme, s9705DerivedArea, data.S9705Unit, colourS9705Derived, true)
	}

	// Everything inside the plot is clipped to it
	plotClip := clip.Rect(area.rect).Push(gtx.Ops)
	if data.ShowDetector && data.ProvisionalFrom < len(data.Raw) {
		left := area.x(float64(data.ProvisionalFrom) / samplesPerSecond)
		fillRect(gtx, f32.Pt(left, float32(area.rect.Min.Y)), f32.Pt(float32(area.rect.Max.X), float32(area.rect.Max.Y)),
			colourProvisional)
	}
	if data.ShowTimed {
		drawTimedBands(gtx, theme, area, data)
	}
	if data.ShowDetector {
		graph.drawDetector(gtx, theme, area, data, first, last)
	}
	if showHz {
		strokeSeries(gtx, hzArea, data.S9705Hz, first, last, colourS9705, 1.5)
	}
	if showDetectorDerived {
		strokeSeries(gtx, detectorDerivedArea, data.DetectorDerived, first, last, colourDetectorDerived, 1.2)
	}
	if showS9705Derived {
		strokeSeries(gtx, s9705DerivedArea, data.S9705Derived, first, last, colourS9705Derived, 1.2)
	}
	drawEvents(gtx, theme, area, data.EventSpans, data.ShowDetector, showHz)
	if graph.HasSelection {
		fillRect(gtx, f32.Pt(area.x(graph.Selection[0]), float32(area.rect.Min.Y)),
			f32.Pt(area.x(graph.Selection[1]), float32(area.rect.Max.Y)), colourSelection)
	}
	drawFlags(gtx, theme, area, data.Flags)
	if data.ShowLEDs {
		drawLEDSpans(gtx, area, data.LEDSpans)
	}
	plotClip.Pop()

	strokeRectangle(gtx, area.rect, colourBorder)
	if graph.hovering && image.Pt(int(graph.hoverX), int(graph.hoverY)).In(area.rect) {
		graph.drawReadout(gtx, theme, area, data)
	}
	return layout.Dimensions{Size: size}
}

// drawDetector draws the light detector's traces in fA, each as toggled:
// raw, baseline, processed, rejected marks, min/max lines, timed means.
func (graph *Graph) drawDetector(gtx layout.Context, theme *material.Theme, area plotArea, data GraphData,
	first, last int) {
	if data.ShowRaw {
		strokeSeries(gtx, area, data.Kept, first, last, colourRaw, 1)
	}
	if data.ShowBaseline && data.Baseline != nil {
		strokeSeries(gtx, area, data.Baseline, first, last, colourBaseline, 1.2)
	}
	if data.ShowProcessed {
		strokeSeries(gtx, area, data.Processed, first, last, colourProcessed, 2)
	}
	if data.ShowRejected {
		drawRejected(gtx, area, data, first, last)
	}
	if data.ShowMinMax && data.ShowRaw {
		drawMinMax(gtx, theme, area, data.Kept, first, last, colourRaw, 0)
	}
	if data.ShowMinMax && data.ShowProcessed {
		drawMinMax(gtx, theme, area, data.Processed, first, last, colourProcessed, 1)
	}
	if data.ShowTimed {
		drawTimedMeans(gtx, theme, area, data)
	}
}

// VisibleRange is the sample range [first, last) the view shows out of
// sampleCount samples, as of the graph's latest layout.
func (graph *Graph) VisibleRange(sampleCount int) (first, last int) {
	first = max(0, int(math.Floor(graph.viewStart*samplesPerSecond)))
	last = min(sampleCount, int(math.Ceil(graph.viewEnd*samplesPerSecond))+1)
	return first, last
}

// updateTimeRange sets the view for follow mode: the newest span seconds, or
// everything when span is 0.
func (graph *Graph) updateTimeRange(totalSeconds, span float64) {
	if !graph.Follow && graph.viewEnd > graph.viewStart {
		return
	}
	if span <= 0 {
		graph.viewStart, graph.viewEnd = 0, math.Max(totalSeconds, 10)
		return
	}
	graph.viewEnd = math.Max(totalSeconds, span)
	graph.viewStart = graph.viewEnd - span
}

// handlePointer: wheel zooms time around the mouse, horizontal scroll and
// drag pan; both stop following. With Shift held the wheel zooms and the
// drag pans the y axis instead, which freezes it. With Alt held and
// SelectEnabled the drag selects a time span. The mouse position drives
// the readout. area holds the y range of the previous frame.
func (graph *Graph) handlePointer(gtx layout.Context, area plotArea, totalSeconds float64) {
	areaStack := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
	event.Op(gtx.Ops, graph)
	areaStack.Pop()
	for {
		received, ok := gtx.Event(pointer.Filter{
			Target:  graph,
			Kinds:   pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Move | pointer.Leave | pointer.Enter | pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
			ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
		})
		if !ok {
			break
		}
		pointerEvent, isPointer := received.(pointer.Event)
		if !isPointer {
			continue
		}
		width := graph.viewEnd - graph.viewStart
		shiftHeld := pointerEvent.Modifiers.Contain(key.ModShift)
		shortcutHeld := pointerEvent.Modifiers.Contain(key.ModShortcut)
		switch pointerEvent.Kind {
		case pointer.Scroll:
			if shiftHeld && shortcutHeld && graph.hz.high > graph.hz.low {
				hzArea := area
				hzArea.valueLow, hzArea.valueHigh = graph.hz.low, graph.hz.high
				graph.zoomAxis(&graph.hz, hzArea, pointerEvent)
				continue
			}
			if shiftHeld && graph.values.high > graph.values.low {
				graph.zoomAxis(&graph.values, area, pointerEvent)
				continue
			}
			if pointerEvent.Scroll.Y != 0 {
				anchor := area.secondsAt(pointerEvent.Position.X)
				factor := math.Exp(float64(pointerEvent.Scroll.Y) / 400)
				newWidth := math.Min(math.Max(width*factor, 1), math.Max(totalSeconds, 10)*4)
				graph.viewStart = anchor - (anchor-graph.viewStart)*newWidth/width
				graph.viewEnd = graph.viewStart + newWidth
			}
			if pointerEvent.Scroll.X != 0 {
				shift := float64(pointerEvent.Scroll.X) / float64(area.rect.Dx()) * width
				graph.viewStart, graph.viewEnd = graph.viewStart+shift, graph.viewEnd+shift
			}
			graph.Follow = false
		case pointer.Press:
			gtx.Execute(key.FocusCmd{})
			if graph.SelectEnabled && pointerEvent.Modifiers.Contain(key.ModAlt) {
				seconds := area.secondsAt(pointerEvent.Position.X)
				graph.selecting, graph.HasSelection, graph.Selection = true, false, [2]float64{seconds, seconds}
				continue
			}
			graph.dragging, graph.dragX, graph.dragY = true, pointerEvent.Position.X, pointerEvent.Position.Y
			graph.dragValue = shiftHeld
		case pointer.Drag:
			if graph.selecting {
				graph.Selection[1] = area.secondsAt(pointerEvent.Position.X)
				graph.HasSelection = graph.Selection[1] != graph.Selection[0]
			} else if graph.dragging && graph.dragValue && graph.values.high > graph.values.low {
				shift := float64(pointerEvent.Position.Y-graph.dragY) / float64(area.rect.Dy()) * (graph.values.high - graph.values.low)
				graph.values.low, graph.values.high = graph.values.low+shift, graph.values.high+shift
				graph.dragY = pointerEvent.Position.Y
				graph.YFrozen, graph.fitRequested = true, false
			} else if graph.dragging {
				shift := float64(graph.dragX-pointerEvent.Position.X) / float64(area.rect.Dx()) * width
				graph.viewStart, graph.viewEnd = graph.viewStart+shift, graph.viewEnd+shift
				graph.dragX = pointerEvent.Position.X
				graph.Follow = false
			}
			graph.hoverX, graph.hoverY = pointerEvent.Position.X, pointerEvent.Position.Y
		case pointer.Release, pointer.Cancel:
			graph.dragging, graph.selecting = false, false
		case pointer.Move, pointer.Enter:
			graph.hovering = true
			graph.hoverX, graph.hoverY = pointerEvent.Position.X, pointerEvent.Position.Y
		case pointer.Leave:
			graph.hovering = false
		}
	}
}

// zoomAxis zooms one value axis (fA with Shift, Hz with Shift + Cmd, Ctrl on
// Windows) around the value under the mouse; area is that axis's plot area.
// A mouse wheel with Shift may arrive as horizontal scroll, so either
// direction counts. Like any change by hand, it freezes the y mode.
func (graph *Graph) zoomAxis(axis *dynamicAxis, area plotArea, pointerEvent pointer.Event) {
	amount := pointerEvent.Scroll.Y
	if amount == 0 {
		amount = pointerEvent.Scroll.X
	}
	anchor := area.valueAt(pointerEvent.Position.Y)
	factor := math.Exp(float64(amount) / 400)
	axis.low = anchor - (anchor-axis.low)*factor
	axis.high = anchor + (axis.high-anchor)*factor
	graph.YFrozen, graph.fitRequested = true, false
}

// updateValueRanges sets the fA axis (light detector shown), the Hz axis
// (S9705 shown, with data) and each shown Processed trace axis for the
// visible samples, all by the one y mode: Fit fits all once and freezes,
// frozen holds all, dynamic fits and holds each (dynamicAxis.update).
func (graph *Graph) updateValueRanges(now time.Time, data GraphData, first, last int) {
	view := viewKey{follow: graph.Follow, span: data.SpanSeconds}
	if !graph.Follow {
		view.start, view.end = graph.viewStart, graph.viewEnd
	}
	fit := graph.fitRequested
	if data.ShowDetector {
		low, high, found := dataExtent(data, first, last)
		graph.values.update(now, low, high, found, view, fit, graph.YFrozen)
	}
	if data.ShowS9705 && data.HasS9705 {
		low, high, found := seriesExtent(data.S9705Hz, first, last)
		graph.hz.update(now, low, high, found, view, fit, graph.YFrozen)
	}
	if data.ShowDetector && data.ShowDetectorDerived {
		low, high, found := seriesExtent(data.DetectorDerived, first, last)
		graph.detectorDerived.update(now, low, high, found, view, fit, graph.YFrozen)
	}
	if data.ShowS9705 && data.HasS9705 && data.ShowS9705Derived {
		low, high, found := seriesExtent(data.S9705Derived, first, last)
		graph.s9705Derived.update(now, low, high, found, view, fit, graph.YFrozen)
	}
	if fit {
		graph.YFrozen, graph.fitRequested = true, false
	}
}

// paddedRange adds headroom (a fraction of the data span) on each side; a
// flat signal gets a small fixed margin, no data gives 0 .. 1.
func paddedRange(low, high float64, found bool, headroom float64) (float64, float64) {
	if !found {
		return 0, 1
	}
	padding := (high - low) * headroom
	if padding < 1e-3 {
		padding = math.Max(math.Abs(high)*1e-4, 0.5)
	}
	return low - padding, high + padding
}

// dataExtent is the lowest and highest visible value of the processed signal
// and the kept raw samples (rejected ones are left out so a spike does not
// flatten the trace); found is false when nothing is visible.
func dataExtent(data GraphData, first, last int) (low, high float64, found bool) {
	low, high = math.Inf(1), math.Inf(-1)
	include := func(value float64) {
		if !math.IsNaN(value) {
			low, high = math.Min(low, value), math.Max(high, value)
		}
	}
	for index := first; index < last; index++ {
		if data.ShowProcessed && index < len(data.Processed) {
			include(data.Processed[index])
		}
		if data.ShowRaw && index < len(data.Rejected) && !data.Rejected[index] {
			include(data.Raw[index])
		}
	}
	return low, high, !math.IsInf(low, 1)
}

// seriesExtent is the lowest and highest non-NaN value in [first, last) of
// values (the range is cut to the series' length); found is false when there
// is none.
func seriesExtent(values []float64, first, last int) (low, high float64, found bool) {
	low, high = math.Inf(1), math.Inf(-1)
	for index := max(first, 0); index < min(last, len(values)); index++ {
		if !math.IsNaN(values[index]) {
			low, high = math.Min(low, values[index]), math.Max(high, values[index])
		}
	}
	return low, high, !math.IsInf(low, 1)
}

// drawMinMax draws the visible minimum and maximum of a series as dashed
// lines in its colour, each labelled outside the band (max above its line,
// min below), at the left edge (alignX 0) or the right edge (alignX 1) so
// two series' labels do not cover each other.
func drawMinMax(gtx layout.Context, theme *material.Theme, area plotArea, values []float64, first, last int,
	colour color.NRGBA, alignX float32) {
	low, high, found := seriesExtent(values, first, last)
	if !found {
		return
	}
	colour.A = 255
	dash, gap := float32(gtx.Dp(6)), float32(gtx.Dp(4))
	margin := float32(gtx.Dp(6))
	labelX := float32(area.rect.Min.X) + margin + alignX*(float32(area.rect.Dx())-2*margin)
	for _, line := range []struct {
		name   string
		value  float64
		alignY float32
		offset unit.Dp
	}{{"max", high, 1, -2}, {"min", low, 0, 2}} {
		if !area.rowVisible(area.yPrecise(line.value)) {
			continue
		}
		row := area.y(line.value)

		// Dashes across the plot
		for x := float32(area.rect.Min.X); x < float32(area.rect.Max.X); x += dash + gap {
			fillRect(gtx, f32.Pt(x, row), f32.Pt(min(x+dash, float32(area.rect.Max.X)), row+1), colour)
		}
		label := line.name + " " + formatFemtoamps(line.value, 1)
		drawText(gtx, theme, label, labelX, row+float32(gtx.Dp(line.offset)), alignX, line.alignY, colour, 11)
	}
}

// niceStep is a 1-2-5 step that gives about count intervals over span.
func niceStep(span float64, count int) float64 {
	raw := span / float64(max(count, 1))
	magnitude := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, multiple := range []float64{1, 2, 5, 10} {
		if raw <= multiple*magnitude {
			return multiple * magnitude
		}
	}
	return 10 * magnitude
}

// niceTimeStep picks a time grid step in seconds that reads well on a clock.
func niceTimeStep(span float64, count int) float64 {
	raw := span / float64(max(count, 1))
	for _, step := range []float64{0.05, 0.1, 0.2, 0.5, 1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600,
		7200, 14400} {
		if raw <= step {
			return step
		}
	}
	return niceStep(span, count)
}

// drawGrid draws the time grid and labels, and with showValues the fA grid
// lines and labels on the left.
func (graph *Graph) drawGrid(gtx layout.Context, theme *material.Theme, area plotArea, showValues bool) {
	if showValues {
		valueStep := niceStep(area.valueHigh-area.valueLow, max(area.rect.Dy()/gtx.Dp(46), 2))
		decimals := max(0, int(-math.Floor(math.Log10(valueStep))))
		for value := math.Ceil(area.valueLow/valueStep) * valueStep; value <= area.valueHigh; value += valueStep {
			row := area.y(value)
			fillRect(gtx, f32.Pt(float32(area.rect.Min.X), row), f32.Pt(float32(area.rect.Max.X), row+1), colourGrid)
			drawText(gtx, theme, formatFemtoamps(value, decimals), float32(area.rect.Min.X-gtx.Dp(8)), row, 1, 0.5,
				colourAxisText, 12)
		}
		drawText(gtx, theme, "fA", float32(area.rect.Min.X+gtx.Dp(4)), float32(area.rect.Min.Y)-float32(gtx.Dp(1)), 0,
			1, colourAxisText, 11)
	}

	timeStep := niceTimeStep(area.timeEnd-area.timeStart, max(area.rect.Dx()/gtx.Dp(90), 2))
	for seconds := math.Ceil(area.timeStart/timeStep) * timeStep; seconds <= area.timeEnd; seconds += timeStep {
		column := area.x(seconds)
		fillRect(gtx, f32.Pt(column, float32(area.rect.Min.Y)), f32.Pt(column+1, float32(area.rect.Max.Y)), colourGrid)
		drawText(gtx, theme, formatClock(seconds, timeStep), column, float32(area.rect.Max.Y+gtx.Dp(6)), 0.5, 0,
			colourAxisText, 12)
	}
}

// drawHzAxis labels the S9705's Hz axis on the right in its colour, with
// grid lines across the plot when gridLines is set (the fA axis is hidden).
func drawHzAxis(gtx layout.Context, theme *material.Theme, area plotArea, gridLines bool) {
	drawAxisLabels(gtx, theme, area, float32(area.rect.Max.X+gtx.Dp(8)), 0, colourS9705, 12, gridLines)
	drawText(gtx, theme, "Hz", float32(area.rect.Max.X-gtx.Dp(4)), float32(area.rect.Min.Y)-float32(gtx.Dp(1)), 1, 1,
		colourS9705, 11)
}

// drawDerivedAxis labels a Processed trace axis just inside the plot, on the
// left edge or the right edge (onRight), in the trace's colour, with its unit
// at the top; the labels sit over the plot, so the margins stay as they are.
// A faint line in the same colour marks zero when it is in view.
func drawDerivedAxis(gtx layout.Context, theme *material.Theme, area plotArea, unitText string, colour color.NRGBA,
	onRight bool) {
	if area.rowVisible(area.yPrecise(0)) {
		zeroColour := colour
		zeroColour.A = 70
		row := area.y(0)
		fillRect(gtx, f32.Pt(float32(area.rect.Min.X), row), f32.Pt(float32(area.rect.Max.X), row+1), zeroColour)
	}
	labelX, alignX := float32(area.rect.Min.X+gtx.Dp(4)), float32(0)
	if onRight {
		labelX, alignX = float32(area.rect.Max.X-gtx.Dp(4)), 1
	}
	drawAxisLabels(gtx, theme, area, labelX, alignX, colour, 11, false)
	drawText(gtx, theme, unitText, labelX, float32(area.rect.Min.Y+gtx.Dp(2)), alignX, 0, colour, 11)
}

// drawAxisLabels writes the values of a value axis at its grid rows, at
// labelX (alignX as for drawText), with grid lines across the plot when
// gridLines is set.
func drawAxisLabels(gtx layout.Context, theme *material.Theme, area plotArea, labelX, alignX float32,
	colour color.NRGBA, size unit.Sp, gridLines bool) {
	step := niceStep(area.valueHigh-area.valueLow, max(area.rect.Dy()/gtx.Dp(46), 2))
	decimals := max(0, int(-math.Floor(math.Log10(step))))
	for value := math.Ceil(area.valueLow/step) * step; value <= area.valueHigh; value += step {
		row := area.y(value)
		if gridLines {
			fillRect(gtx, f32.Pt(float32(area.rect.Min.X), row), f32.Pt(float32(area.rect.Max.X), row+1), colourGrid)
		}
		drawText(gtx, theme, formatFemtoamps(value, decimals), labelX, row, alignX, 0.5, colour, size)
	}
}

// strokeSeries draws a series as a line, broken at missing samples. With
// more than two samples per pixel each pixel column is drawn as its min-max
// range, so spikes stay visible at any zoom. Every segment is clipped to a
// band just around the plot before it goes into the path: with a frozen y
// axis a value can be millions of pixels off screen, and such coordinates
// make the renderer run out of memory.
func strokeSeries(gtx layout.Context, area plotArea, values []float64, first, last int, colour color.NRGBA,
	widthDp float32) {
	last = min(last, len(values))
	if last-first < 1 {
		return
	}
	var path clip.Path
	path.Begin(gtx.Ops)
	margin := float64(gtx.Dp(unit.Dp(widthDp)) + 2)
	top, bottom := float64(area.rect.Min.Y)-margin, float64(area.rect.Max.Y)+margin

	// penDown: the previous point continues the line; pathOpen: the path's
	// pen is at lastEnd, so a segment starting there needs no MoveTo
	penDown, pathOpen := false, false
	var previousX, previousY float64
	var lastEnd f32.Point
	point := func(x float32, y float64) {
		if !penDown {
			previousX, previousY, penDown, pathOpen = float64(x), y, true, false
			return
		}
		start, end, visible := clipSegmentToRows(previousX, previousY, float64(x), y, top, bottom)
		previousX, previousY = float64(x), y
		if !visible {
			pathOpen = false
			return
		}
		if !pathOpen || start != lastEnd {
			path.MoveTo(start)
		}
		path.LineTo(end)
		lastEnd, pathOpen = end, true
	}
	samplesPerPixel := float64(last-first) / float64(area.rect.Dx())
	if samplesPerPixel <= 2 {
		for index := first; index < last; index++ {
			if math.IsNaN(values[index]) {
				penDown = false
				continue
			}
			point(area.x(float64(index)/samplesPerSecond), area.yPrecise(values[index]))
		}
	} else {
		for column := area.rect.Min.X; column < area.rect.Max.X; column++ {
			from := max(first, int(area.secondsAt(float32(column))*samplesPerSecond))
			to := min(last, int(area.secondsAt(float32(column+1))*samplesPerSecond))
			low, high, firstValue, lastValue := math.Inf(1), math.Inf(-1), math.NaN(), math.NaN()
			for index := from; index < to; index++ {
				value := values[index]
				if math.IsNaN(value) {
					continue
				}
				if math.IsNaN(firstValue) {
					firstValue = value
				}
				lastValue = value
				low, high = math.Min(low, value), math.Max(high, value)
			}
			if math.IsNaN(firstValue) {
				if to > from {
					penDown = false
				}
				continue
			}
			x := float32(column)
			point(x, area.yPrecise(firstValue))
			point(x, area.yPrecise(low))
			point(x, area.yPrecise(high))
			point(x, area.yPrecise(lastValue))
		}
	}
	width := float32(gtx.Dp(unit.Dp(widthDp)))
	paint.FillShape(gtx.Ops, colour, clip.Stroke{Path: path.End(), Width: width}.Op())
}

// clipSegmentToRows clips the segment (x0, y0)-(x1, y1) to the rows
// top .. bottom; visible is false when no part of it lies there.
func clipSegmentToRows(x0, y0, x1, y1, top, bottom float64) (start, end f32.Point, visible bool) {
	if (y0 < top && y1 < top) || (y0 > bottom && y1 > bottom) {
		return start, end, false
	}
	enter, exit := 0.0, 1.0
	if dy := y1 - y0; dy != 0 {
		atTop, atBottom := (top-y0)/dy, (bottom-y0)/dy
		enter = math.Max(enter, math.Min(atTop, atBottom))
		exit = math.Min(exit, math.Max(atTop, atBottom))
	}
	if enter > exit {
		return start, end, false
	}
	start = f32.Pt(float32(x0+(x1-x0)*enter), float32(y0+(y1-y0)*enter))
	end = f32.Pt(float32(x0+(x1-x0)*exit), float32(y0+(y1-y0)*exit))
	return start, end, true
}

// drawRejected marks each rejected sample (at most one per pixel column) with
// a small square at its raw value, held at the plot edge when off scale.
func drawRejected(gtx layout.Context, area plotArea, data GraphData, first, last int) {
	half := float32(gtx.Dp(2))
	lastColumn := math.MinInt
	for index := first; index < min(last, len(data.Rejected)); index++ {
		if !data.Rejected[index] {
			continue
		}
		x := area.x(float64(index) / samplesPerSecond)
		y := area.y(data.Raw[index])
		y = float32(math.Min(math.Max(float64(y), float64(area.rect.Min.Y)+float64(half)),
			float64(area.rect.Max.Y)-float64(half)))
		if int(x) == lastColumn {
			continue
		}
		lastColumn = int(x)
		fillRect(gtx, f32.Pt(x-half, y-half), f32.Pt(x+half, y+half), colourRejected)
	}
}

// drawTimedBands shades each timed average under the traces; the running
// one is shaded up to the newest sample.
func drawTimedBands(gtx layout.Context, theme *material.Theme, area plotArea, data GraphData) {
	top, bottom := float32(area.rect.Min.Y), float32(area.rect.Max.Y)
	for _, result := range data.Timed {
		left := area.x(float64(result.StartIndex) / samplesPerSecond)
		right := area.x(float64(result.EndIndex) / samplesPerSecond)
		fillRect(gtx, f32.Pt(left, top), f32.Pt(right, bottom), colourTimedBand)
	}
	if pending := data.Pending; pending != nil {
		left := area.x(float64(pending.StartIndex) / samplesPerSecond)
		right := area.x(float64(min(pending.EndIndex, len(data.Raw))) / samplesPerSecond)
		fillRect(gtx, f32.Pt(left, top), f32.Pt(right, bottom), colourTimedBand)
		drawText(gtx, theme, fmt.Sprintf("#%d", pending.Number), left+float32(gtx.Dp(4)), top+float32(gtx.Dp(4)), 0, 0,
			colourTimedLine, 12)
	}
}

// drawTimedMeans draws each timed average's processed mean as a line with a
// label, over the traces.
func drawTimedMeans(gtx layout.Context, theme *material.Theme, area plotArea, data GraphData) {
	for _, result := range data.Timed {
		if math.IsNaN(result.MeanProcessed) {
			continue
		}
		left := area.x(float64(result.StartIndex) / samplesPerSecond)
		right := area.x(float64(result.EndIndex) / samplesPerSecond)
		if !area.rowVisible(area.yPrecise(result.MeanProcessed)) {
			continue
		}
		row := area.y(result.MeanProcessed)
		fillRect(gtx, f32.Pt(left, row-1), f32.Pt(right, row+1), colourTimedLine)
		label := fmt.Sprintf("#%d  %s fA", result.Number, formatFemtoamps(result.MeanProcessed, 2))
		drawText(gtx, theme, label, left+float32(gtx.Dp(8)), row-float32(gtx.Dp(8)), 0, 1, colourTimedLine, 12,
			colourReadoutBack)
	}
}

// drawLEDSpans draws each LED on-span as a bar in the LED's colour along the
// top edge of the plot, over the traces.
func drawLEDSpans(gtx layout.Context, area plotArea, spans []LEDSpan) {
	top := float32(area.rect.Min.Y)
	bottom := top + float32(gtx.Dp(6))
	for _, span := range spans {
		colour := colourLEDRed
		if span.Colour == "blue" {
			colour = colourLEDBlue
		}
		left := area.x(float64(span.Start) / samplesPerSecond)
		right := area.x(float64(span.End) / samplesPerSecond)
		fillRect(gtx, f32.Pt(left, top), f32.Pt(right, bottom), colour)
	}
}

// SelectedSamples is the selection as a sample range [start, end) within
// sampleCount samples; ok is false without a selection of at least two
// samples.
func (graph *Graph) SelectedSamples(sampleCount int) (start, end int, ok bool) {
	low, high := min(graph.Selection[0], graph.Selection[1]), max(graph.Selection[0], graph.Selection[1])
	start = max(0, int(math.Floor(low*samplesPerSecond)))
	end = min(sampleCount, int(math.Ceil(high*samplesPerSecond)))
	return start, end, graph.HasSelection && end-start >= 2
}

// eventSpan is one event as drawn: its signal, samples [Start, End), label,
// and whether it is a shape (else a sigmoid event).
type eventSpan struct {
	Signal     string
	Start, End int
	Label      string
	Shape      bool
}

// eventSpans are the sigmoid events and shapes as drawn, each labelled
// (eventLabel, shapeLabel).
func eventSpans(events []DetectedEvent, shapes []ShapeEvent) []eventSpan {
	spans := []eventSpan{}
	for _, event := range events {
		spans = append(spans, eventSpan{Signal: event.Signal, Start: event.Start, End: event.End,
			Label: eventLabel(event)})
	}
	for _, shape := range shapes {
		spans = append(spans, eventSpan{Signal: shape.Signal, Start: shape.Start, End: shape.End,
			Label: shapeLabel(shape), Shape: true})
	}
	return spans
}

// drawEvents shades each event span in its colour (light detector spans
// with showLight, S9705 spans with showS9705), labelled near the bottom: a
// sigmoid event from its 10 % to its 90 % point in its sensor's colour, a
// shape over its window in the shape colour, its label a row higher.
func drawEvents(gtx layout.Context, theme *material.Theme, area plotArea, spans []eventSpan, showLight,
	showS9705 bool) {
	top, bottom := float32(area.rect.Min.Y), float32(area.rect.Max.Y)
	for _, span := range spans {
		colour, textColour, labelRaise := colourEventLight, colourProcessed, 24
		if span.Signal == eventSignalS9705 {
			colour, textColour = colourEventS9705, colourS9705
		}
		if span.Shape {
			colour, textColour, labelRaise = colourShapeFill, colourShapeText, 44
		}
		if (span.Signal == eventSignalS9705 && !showS9705) || (span.Signal != eventSignalS9705 && !showLight) {
			continue
		}
		left := area.x(float64(span.Start) / samplesPerSecond)
		right := max(area.x(float64(span.End)/samplesPerSecond), left+2)
		fillRect(gtx, f32.Pt(left, top), f32.Pt(right, bottom), colour)
		drawText(gtx, theme, span.Label, left+float32(gtx.Dp(4)), bottom-float32(gtx.Dp(unit.Dp(labelRaise))), 0, 0,
			textColour, 12, colourReadoutBack)
	}
}

// eventLabel is an event's type and steepest rate with its unit per second.
func eventLabel(event DetectedEvent) string {
	return fmt.Sprintf("%s · %.3g %s/s", event.Type, event.RatePerSecond, eventSignalUnits[event.Signal])
}

// shapeLabel is a shape's type and correlation.
func shapeLabel(shape ShapeEvent) string {
	return fmt.Sprintf("%s · r %.2f", shape.Type, shape.Score)
}

// drawFlags draws each flag and temperature mark as a vertical line with its
// label (flagLabel) near the top of the plot, over the traces.
func drawFlags(gtx layout.Context, theme *material.Theme, area plotArea, flags []UserFlag) {
	top, bottom := float32(area.rect.Min.Y), float32(area.rect.Max.Y)
	for _, flag := range flags {
		x := area.x(float64(flag.Index) / samplesPerSecond)
		fillRect(gtx, f32.Pt(x-1, top), f32.Pt(x+1, bottom), colourFlag)
		if label := flagLabel(flag); label != "" {
			drawText(gtx, theme, label, x+float32(gtx.Dp(8)), top+float32(gtx.Dp(28)), 0, 0, colourFlag, 12,
				colourReadoutBack)
		}
	}
}

// flagLabel is a flag's text with its ADC temperature, if it has one, after
// " · " (just the temperature without text).
func flagLabel(flag UserFlag) string {
	if math.IsNaN(flag.TempC) {
		return flag.Text
	}
	temp := fmt.Sprintf("%.2f °C", flag.TempC)
	if flag.Text == "" {
		return temp
	}
	return flag.Text + " · " + temp
}

// drawReadout draws the cursor line and a box with time, raw and processed
// (filtered) values, the S9705 and the shown Processed traces at the sample
// under the mouse.
func (graph *Graph) drawReadout(gtx layout.Context, theme *material.Theme, area plotArea, data GraphData) {
	fillRect(gtx, f32.Pt(graph.hoverX, float32(area.rect.Min.Y)), f32.Pt(graph.hoverX+1, float32(area.rect.Max.Y)),
		colourCursor)
	seconds := area.secondsAt(graph.hoverX)
	index := int(math.Round(seconds * samplesPerSecond))
	if index < 0 || index >= len(data.Raw) {
		return
	}
	lines := []string{"t " + formatClock(seconds, 0.05)}
	if data.ShowDetector {
		lines = append(lines, "raw "+formatValue(data.Raw[index]))
		if index < len(data.Processed) {
			lines = append(lines, "filtered "+formatValue(data.Processed[index]))
		}
		if index < len(data.Rejected) && data.Rejected[index] {
			lines = append(lines, "rejected")
		}
	}
	if data.ShowS9705 && index < len(data.S9705Hz) && !math.IsNaN(data.S9705Hz[index]) {
		lines = append(lines, "S9705 "+formatFemtoamps(data.S9705Hz[index], 2)+" Hz")
	}
	if data.ShowDetector && data.ShowDetectorDerived && index < len(data.DetectorDerived) &&
		!math.IsNaN(data.DetectorDerived[index]) {
		lines = append(lines, "processed "+formatFemtoamps(data.DetectorDerived[index], 2)+" "+data.DetectorUnit)
	}
	if data.ShowS9705 && data.ShowS9705Derived && index < len(data.S9705Derived) && !math.IsNaN(data.S9705Derived[index]) {
		lines = append(lines, "S9705 processed "+formatFemtoamps(data.S9705Derived[index], 2)+" "+data.S9705Unit)
	}
	text := strings.Join(lines, "\n")
	x := graph.hoverX + float32(gtx.Dp(10))
	alignX := float32(0)
	if graph.hoverX > float32(area.rect.Max.X-gtx.Dp(180)) {
		x, alignX = graph.hoverX-float32(gtx.Dp(10)), 1
	}
	drawText(gtx, theme, text, x, float32(area.rect.Min.Y+gtx.Dp(8)), alignX, 0, colourAxisText, 12,
		colourReadoutBack)
}

// formatValue is a fA value with two decimals and a unit, or "missing".
func formatValue(value float64) string {
	if math.IsNaN(value) {
		return "missing"
	}
	return formatFemtoamps(value, 2) + " fA"
}

// formatFemtoamps formats a value with the given decimals and a thin
// thousands separator.
func formatFemtoamps(value float64, decimals int) string {
	text := fmt.Sprintf("%.*f", decimals, value)
	sign := ""
	if strings.HasPrefix(text, "-") {
		sign, text = "-", text[1:]
	}
	whole, fraction, hasFraction := strings.Cut(text, ".")
	var grouped strings.Builder
	for position, digit := range whole {
		if position > 0 && (len(whole)-position)%3 == 0 {
			grouped.WriteRune(',')
		}
		grouped.WriteRune(digit)
	}
	if hasFraction {
		return sign + grouped.String() + "." + fraction
	}
	return sign + grouped.String()
}

// formatClock formats elapsed seconds as m:ss or h:mm:ss, with tenths or
// hundredths when the step is below a second.
func formatClock(seconds, step float64) string {
	sign := ""
	if seconds < 0 {
		sign, seconds = "-", -seconds
	}
	decimals := 0
	if step < 1 {
		decimals = 1
	}
	if step < 0.1 {
		decimals = 2
	}
	whole := int(seconds)
	hours, minutes := whole/3600, whole/60%60
	secondsText := fmt.Sprintf("%.*f", decimals, seconds-float64(whole/60*60))
	if wholeSeconds, _, _ := strings.Cut(secondsText, "."); len(wholeSeconds) < 2 {
		secondsText = "0" + secondsText
	}
	if hours > 0 {
		return fmt.Sprintf("%s%d:%02d:%s", sign, hours, minutes, secondsText)
	}
	return fmt.Sprintf("%s%d:%s", sign, minutes, secondsText)
}

// fillRect fills the rectangle between two corners.
func fillRect(gtx layout.Context, from, to f32.Point, colour color.NRGBA) {
	rect := image.Rect(int(math.Floor(float64(from.X))), int(math.Floor(float64(from.Y))),
		int(math.Ceil(float64(to.X))), int(math.Ceil(float64(to.Y))))
	paint.FillShape(gtx.Ops, colour, clip.Rect(rect).Op())
}

// strokeRectangle draws a one-pixel outline.
func strokeRectangle(gtx layout.Context, rect image.Rectangle, colour color.NRGBA) {
	paint.FillShape(gtx.Ops, colour, clip.Stroke{Path: clip.Rect(rect).Path(), Width: 1}.Op())
}

// drawText draws text with its anchor at (x, y): alignX / alignY 0 = left /
// top, 0.5 = centre, 1 = right / bottom. An optional background colour
// draws a box behind it.
func drawText(gtx layout.Context, theme *material.Theme, text string, x, y, alignX, alignY float32,
	colour color.NRGBA, size unit.Sp, background ...color.NRGBA) {
	label := material.Label(theme, size, text)
	label.Color = colour
	measure := gtx
	measure.Constraints = layout.Constraints{Max: image.Pt(4000, 4000)}
	macro := op.Record(gtx.Ops)
	dimensions := label.Layout(measure)
	call := macro.Stop()
	left := int(x - alignX*float32(dimensions.Size.X))
	top := int(y - alignY*float32(dimensions.Size.Y))
	if len(background) > 0 {
		padding := gtx.Dp(5)
		box := image.Rect(left-padding, top-padding, left+dimensions.Size.X+padding, top+dimensions.Size.Y+padding)
		paint.FillShape(gtx.Ops, background[0], clip.UniformRRect(box, gtx.Dp(4)).Op(gtx.Ops))
		strokeRectangle(gtx, box, colourBorder)
	}
	offset := op.Offset(image.Pt(left, top)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	offset.Pop()
}
