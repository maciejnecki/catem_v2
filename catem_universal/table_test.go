package main

import (
	"math"
	"testing"
)

// The heatmap runs pale (lowest mean) to deep (highest mean); a CV above the
// flag turns sd processed amber; with the heatmap off only the band shows.
func TestHeatmapColours(test *testing.T) {
	application := &App{settings: defaultSettings()}
	results := []TimedResult{
		{MeanProcessed: 100, SdProcessed: 1},
		{MeanProcessed: 300, SdProcessed: 30},
		{MeanProcessed: math.NaN(), SdProcessed: math.NaN()},
	}
	low, high, found := heatRange(results)
	if !found || low != 100 || high != 300 {
		test.Fatalf("range %v .. %v found %v", low, high, found)
	}

	off := application.cellColours(&results[1], low, high)
	if off[columnMeanProcessed].background != colourProcessedShade {
		test.Fatal("heatmap off: mean processed not on the plain band")
	}

	application.settings.Heatmap = true
	lowest := application.cellColours(&results[0], low, high)
	highest := application.cellColours(&results[1], low, high)
	missing := application.cellColours(&results[2], low, high)
	if lowest[columnMeanProcessed].background != colourHeatLow || highest[columnMeanProcessed].background != colourHeatHigh {
		test.Fatalf("heat ends %v / %v", lowest[columnMeanProcessed].background, highest[columnMeanProcessed].background)
	}
	if highest[columnMeanProcessed].text != colourCard {
		test.Fatal("deep cell without white text")
	}
	if lowest[columnSdProcessed].background == colourCVFlag || highest[columnSdProcessed].background != colourCVFlag {
		test.Fatal("CV flag wrong: 1 % must not flag, 10 % must flag at 5 %")
	}
	if missing[columnMeanProcessed].background != colourProcessedShade {
		test.Fatal("missing mean coloured")
	}
}
