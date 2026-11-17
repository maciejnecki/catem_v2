package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// Diagnostics colours.
var (
	colourKept      = color.NRGBA{R: 110, G: 118, B: 132, A: 255}
	colourReference = color.NRGBA{R: 190, G: 196, B: 206, A: 255}
	colourBest      = colourGood
	colourAmber     = color.NRGBA{R: 200, G: 120, B: 0, A: 255}
)

// diagnosticsRefresh is how often the diagnostics are recomputed while shown.
const diagnosticsRefresh = 500 * time.Millisecond

// VisibleSamples returns the sample range [first, last) the graph shows,
// following the newest data in follow mode even while the graph is hidden.
func (graph *Graph) VisibleSamples(totalSamples int, span float64) (first, last int) {
	graph.updateTimeRange(float64(totalSamples)/samplesPerSecond, span)
	first = max(0, int(math.Floor(graph.viewStart*samplesPerSecond)))
	last = min(totalSamples, int(math.Ceil(graph.viewEnd*samplesPerSecond))+1)
	return first, max(first, last)
}

// updateDiagnostics recomputes the diagnostics for the visible window at
// most every diagnosticsRefresh.
func (application *App) updateDiagnostics(gtx C) {
	if gtx.Now.Sub(application.diagnosticsTime) < diagnosticsRefresh {
		return
	}
	application.diagnosticsTime = gtx.Now
	first, last := application.graph.VisibleSamples(len(application.session.Raw), application.settings.SpanSeconds)
	application.diagnostics = computeDiagnostics(application.session.Raw, application.processor.result, first, last,
		application.settings.Processing, application.settings.TimedSeconds)
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(diagnosticsRefresh)})
}

// layoutDiagnostics is the diagnostics view in place of the graph: the
// Allan plot on the left, the numbers and recommendations on the right.
func (application *App) layoutDiagnostics(gtx C) D {
	application.updateDiagnostics(gtx)
	diagnostics := application.diagnostics
	if !diagnostics.Known {
		return layout.Center.Layout(gtx, application.text(fmt.Sprintf(
			"Diagnostics need at least %d s of data in the visible window (pan or widen the view).",
			minimumDiagnosticSamples/samplesPerSecond), colourMuted))
	}
	return layout.Flex{}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D {
			gtx.Constraints.Min = gtx.Constraints.Max
			drawAllan(gtx, application.theme, diagnostics, application.settings.TimedSeconds)
			return D{Size: gtx.Constraints.Max}
		}),
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(380), gtx.Dp(380)
			return layout.Inset{Left: unit.Dp(16)}.Layout(gtx, application.layoutDiagnosticNumbers)
		}),
	)
}

// layoutDiagnosticNumbers lists the measures and the recommendations.
func (application *App) layoutDiagnosticNumbers(gtx C) D {
	diagnostics := application.diagnostics
	best := fmt.Sprintf("%s (σ %s fA)", formatSeconds(diagnostics.BestTau), formatFemtoamps(diagnostics.BestAllan, 3))
	if diagnostics.AllanStillFalling {
		best = "not reached in this window"
	}
	rejected := fmt.Sprintf("%.3f %%", diagnostics.RejectedShare*100)
	if !math.IsNaN(diagnostics.ExpectedShare) {
		rejected += fmt.Sprintf(" (Gaussian noise: %.4f %%)", diagnostics.ExpectedShare*100)
	}
	measures := [][2]string{
		{"Window", fmt.Sprintf("%s · %d samples", formatSeconds(diagnostics.WindowSeconds),
			int(math.Round(diagnostics.WindowSeconds*samplesPerSecond)))},
		{"Sample noise", formatFemtoamps(diagnostics.SampleNoise, 3) + " fA (Allan at 0.05 s)"},
		{"Best averaging time", best},
		{"Noise reduction", fmt.Sprintf("%.1f× by the filters", diagnostics.NoiseReduction)},
		{"Step response", fmt.Sprintf("rise %s · delay %s · overshoot %.1f %%", formatSeconds(diagnostics.RiseTime),
			formatSeconds(diagnostics.Delay), diagnostics.Overshoot*100)},
		{"Removed signal r1", fmt.Sprintf("%.2f (noise itself %.2f; warns above %.2f)",
			diagnostics.ResidualCorrelation, diagnostics.NoiseCorrelation,
			diagnostics.NoiseCorrelation+adviceResidualExcess)},
		{"Rejected", rejected},
	}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			label := material.Subtitle2(application.theme, "Filter diagnostics")
			label.Font.Weight = 600
			return layout.Inset{Bottom: unit.Dp(8)}.Layout(gtx, label.Layout)
		}),
	}
	for _, measure := range measures {
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(130), gtx.Dp(130)
						return application.text(measure[0], colourMuted)(gtx)
					}),
					layout.Flexed(1, application.text(measure[1], color.NRGBA{A: 255})),
				)
			})
		}))
	}
	children = append(children, layout.Rigid(func(gtx C) D {
		label := material.Subtitle2(application.theme, "Recommendations")
		label.Font.Weight = 600
		return layout.Inset{Top: unit.Dp(10), Bottom: unit.Dp(6)}.Layout(gtx, label.Layout)
	}))
	for _, warning := range diagnostics.Warnings {
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(warningTriangle),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Flexed(1, application.text(warning, colourAmber)),
				)
			})
		}))
	}
	for _, advice := range diagnostics.Advice {
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, application.text("• "+advice, colourGood))
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// warningTriangle draws a small amber warning sign (a triangle with "!").
func warningTriangle(gtx C) D {
	size := gtx.Dp(16)
	side := float32(size)
	var triangle clip.Path
	triangle.Begin(gtx.Ops)
	triangle.MoveTo(f32.Pt(side/2, side*0.06))
	triangle.LineTo(f32.Pt(side, side*0.94))
	triangle.LineTo(f32.Pt(0, side*0.94))
	triangle.Close()
	paint.FillShape(gtx.Ops, colourAmber, clip.Outline{Path: triangle.End()}.Op())
	barWidth := max(gtx.Dp(2), 1)
	left := size/2 - barWidth/2
	paint.FillShape(gtx.Ops, colourCard, clip.Rect(image.Rect(left, size*36/100, left+barWidth, size*66/100)).Op())
	paint.FillShape(gtx.Ops, colourCard, clip.Rect(image.Rect(left, size*74/100, left+barWidth, size*84/100)).Op())
	return D{Size: image.Pt(size, size)}
}

// logArea maps log10 averaging time and log10 Allan deviation to pixels.
type logArea struct {
	rect                    image.Rectangle
	tauLow, tauHigh         float64
	deviationLow, deviation float64
}

func (area logArea) x(tau float64) float32 {
	fraction := (math.Log10(tau) - area.tauLow) / (area.tauHigh - area.tauLow)
	return float32(area.rect.Min.X) + float32(fraction)*float32(area.rect.Dx())
}

func (area logArea) y(deviation float64) float32 {
	fraction := (math.Log10(deviation) - area.deviationLow) / (area.deviation - area.deviationLow)
	return float32(area.rect.Max.Y) - float32(fraction)*float32(area.rect.Dy())
}

// drawAllan draws the log-log Allan plot: kept raw and processed curves, the
// white-noise slope through the first kept point, and markers at the best
// averaging time and the timed length.
func drawAllan(gtx C, theme *material.Theme, diagnostics Diagnostics, timedSeconds float64) {
	size := gtx.Constraints.Max
	area := logArea{rect: image.Rect(gtx.Dp(84), gtx.Dp(30), size.X-gtx.Dp(18), size.Y-gtx.Dp(44))}
	if area.rect.Dx() < 40 || area.rect.Dy() < 40 {
		return
	}
	taus := diagnostics.Taus
	area.tauLow = math.Log10(taus[0]) - 0.05
	area.tauHigh = math.Log10(math.Max(taus[len(taus)-1], timedSeconds)) + 0.05
	low, high := math.Inf(1), math.Inf(-1)
	for _, curve := range [][]float64{diagnostics.AllanKept, diagnostics.AllanProcessed} {
		for _, value := range curve {
			if value > 0 {
				low, high = math.Min(low, value), math.Max(high, value)
			}
		}
	}
	if math.IsInf(low, 1) {
		return
	}
	area.deviationLow, area.deviation = math.Log10(low)-0.1, math.Log10(high)+0.1

	paint.FillShape(gtx.Ops, colourBackground, clip.Rect{Max: size}.Op())
	drawLogGrid(gtx, theme, area)
	plotClip := clip.Rect(area.rect).Push(gtx.Ops)

	// Markers: timed length (amber) and best averaging time (green)
	top, bottom := float32(area.rect.Min.Y), float32(area.rect.Max.Y)
	timedX := area.x(timedSeconds)
	fillRect(gtx, f32.Pt(timedX-1, top), f32.Pt(timedX+1, bottom), colourTimedLine)
	drawText(gtx, theme, fmt.Sprintf("timed %g s", timedSeconds), timedX+float32(gtx.Dp(4)), top+float32(gtx.Dp(4)), 0,
		0, colourTimedLine, 12)
	if !diagnostics.AllanStillFalling {
		bestX := area.x(diagnostics.BestTau)
		fillRect(gtx, f32.Pt(bestX-1, top), f32.Pt(bestX+1, bottom), colourBest)
		drawText(gtx, theme, "best "+formatSeconds(diagnostics.BestTau), bestX+float32(gtx.Dp(4)),
			top+float32(gtx.Dp(22)), 0, 0, colourBest, 12)
	}

	// White-noise slope (-1/2) through the first kept point
	reference := make([]float64, len(taus))
	for index, tau := range taus {
		reference[index] = diagnostics.AllanKept[0] * math.Sqrt(taus[0]/tau)
	}
	strokeLogCurve(gtx, area, taus, reference, colourReference, 1.5, false)
	strokeLogCurve(gtx, area, taus, diagnostics.AllanKept, colourKept, 2, true)
	strokeLogCurve(gtx, area, taus, diagnostics.AllanProcessed, colourProcessed, 2, true)
	plotClip.Pop()
	strokeRectangle(gtx, area.rect, colourBorder)

	// Legend and axis titles
	legend := []struct {
		colour color.NRGBA
		text   string
	}{{colourKept, "kept raw"}, {colourProcessed, "processed"}, {colourReference, "white noise (slope −½)"}}
	legendX := float32(area.rect.Max.X)
	legendY := float32(area.rect.Min.Y - gtx.Dp(22))
	for index := len(legend) - 1; index >= 0; index-- {
		item := legend[index]
		textStart := legendX - float32(len([]rune(item.text))*gtx.Dp(7))
		drawText(gtx, theme, item.text, legendX, legendY, 1, 0, colourAxisText, 12)
		fillRect(gtx, f32.Pt(textStart-float32(gtx.Dp(22)), legendY+float32(gtx.Dp(7))),
			f32.Pt(textStart-float32(gtx.Dp(6)), legendY+float32(gtx.Dp(10))), item.colour)
		legendX = textStart - float32(gtx.Dp(36))
	}
	drawText(gtx, theme, "Allan deviation (fA)", float32(area.rect.Min.X), float32(area.rect.Min.Y-gtx.Dp(6)), 0, 1,
		colourAxisText, 12)
	drawText(gtx, theme, "averaging time τ", float32(area.rect.Min.X+area.rect.Dx()/2),
		float32(area.rect.Max.Y+gtx.Dp(24)), 0.5, 0, colourAxisText, 12)
}

// logTicks are the 1-2-5 values inside [low, high] (log10 bounds); with
// more than two decades only the powers of ten.
func logTicks(low, high float64) []float64 {
	multiples := []float64{1, 2, 5}
	if high-low > 2 {
		multiples = []float64{1}
	}
	var ticks []float64
	for decade := math.Floor(low); decade <= math.Ceil(high); decade++ {
		for _, multiple := range multiples {
			value := multiple * math.Pow(10, decade)
			if logValue := math.Log10(value); logValue >= low && logValue <= high {
				ticks = append(ticks, value)
			}
		}
	}
	return ticks
}

// drawLogGrid draws the grid lines and labels of both log axes.
func drawLogGrid(gtx C, theme *material.Theme, area logArea) {
	for _, deviation := range logTicks(area.deviationLow, area.deviation) {
		row := area.y(deviation)
		fillRect(gtx, f32.Pt(float32(area.rect.Min.X), row), f32.Pt(float32(area.rect.Max.X), row+1), colourGrid)
		decimals := max(0, int(-math.Floor(math.Log10(deviation))))
		drawText(gtx, theme, formatFemtoamps(deviation, decimals), float32(area.rect.Min.X-gtx.Dp(8)), row, 1, 0.5,
			colourAxisText, 12)
	}
	for _, tau := range logTicks(area.tauLow, area.tauHigh) {
		column := area.x(tau)
		fillRect(gtx, f32.Pt(column, float32(area.rect.Min.Y)), f32.Pt(column+1, float32(area.rect.Max.Y)), colourGrid)
		drawText(gtx, theme, formatSeconds(tau), column, float32(area.rect.Max.Y+gtx.Dp(6)), 0.5, 0, colourAxisText,
			12)
	}
}

// strokeLogCurve draws values against taus on the log axes, optionally with
// a dot at each point; non-positive values are skipped.
func strokeLogCurve(gtx C, area logArea, taus, values []float64, colour color.NRGBA, widthDp float32, dots bool) {
	var path clip.Path
	path.Begin(gtx.Ops)
	started := false
	for index, value := range values {
		if value <= 0 {
			continue
		}
		point := f32.Pt(area.x(taus[index]), area.y(value))
		if started {
			path.LineTo(point)
		} else {
			path.MoveTo(point)
			started = true
		}
	}
	paint.FillShape(gtx.Ops, colour, clip.Stroke{Path: path.End(), Width: float32(gtx.Dp(unit.Dp(widthDp)))}.Op())
	if !dots {
		return
	}
	radius := gtx.Dp(3)
	for index, value := range values {
		if value <= 0 {
			continue
		}
		center := image.Pt(int(area.x(taus[index])), int(area.y(value)))
		dot := image.Rect(center.X-radius, center.Y-radius, center.X+radius, center.Y+radius)
		paint.FillShape(gtx.Ops, colour, clip.Ellipse(dot).Op(gtx.Ops))
	}
}
