package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// AppSettings is everything the user sets, saved as universal_settings.json
// in the data folder. ShowProcessed is the Filtered trace on screen and
// ShowDetectorDerived / ShowS9705Derived the Processed traces (see the naming
// note in derived.go).
type AppSettings struct {
	Processing    ProcessingSettings `json:"processing"`
	TimedSeconds  float64            `json:"timed_s"`
	StabilityK    float64            `json:"stability_k"`
	Heatmap       bool               `json:"heatmap"`
	CVFlagPercent float64            `json:"cv_flag_percent"`
	SpanSeconds   float64            `json:"span_s"`
	ShowRaw       bool               `json:"show_raw"`
	ShowRejected  bool               `json:"show_rejected"`
	ShowProcessed bool               `json:"show_processed"`
	ShowBaseline  bool               `json:"show_baseline"`
	ShowTimed     bool               `json:"show_timed"`
	ShowMinMax    bool               `json:"show_min_max"`
	ShowDetector  bool               `json:"show_detector"`
	ShowS9705     bool               `json:"show_s9705"`
	S9705GateSec  float64            `json:"s9705_gate_s"`
	ShowLEDs      bool               `json:"show_leds"`

	ShowDetectorDerived bool            `json:"show_detector_derived"`
	ShowS9705Derived    bool            `json:"show_s9705_derived"`
	Derived             DerivedSettings `json:"derived"`

	PeriodicTemp        bool    `json:"periodic_adc_temp"`
	PeriodicTempSeconds float64 `json:"periodic_adc_temp_s"`

	AutoMode          bool    `json:"auto_mode"`
	AutoSettleSeconds float64 `json:"auto_settle_s"`
	AutoReads         int     `json:"auto_reads"`
	AutoBreakSeconds  float64 `json:"auto_break_s"`

	LEDBlueSeconds float64 `json:"led_blue_s"`
	LEDRedSeconds  float64 `json:"led_red_s"`

	Events EventSettings `json:"events"`
	Shapes ShapeSettings `json:"shapes"`
}

// EventSettings control the sigmoid event detection: on or off, in which
// signals, the smallest step (in plateau noise sds), how long the new level
// must be stable, how long the change may take, and how near (in RMS
// spreads, see eventTypeStats.distance) an event must lie to a trained type
// to be named after it.
type EventSettings struct {
	Enabled              bool    `json:"enabled"`
	Light                bool    `json:"light"`
	S9705                bool    `json:"s9705"`
	MinStep              float64 `json:"min_step_noise"`
	PlateauSeconds       float64 `json:"plateau_s"`
	MaxTransitionSeconds float64 `json:"max_transition_s"`
	MatchTolerance       float64 `json:"match_tolerance"`
}

// ShapeSettings control the arbitrary shape detection (shapes.go): on or
// off, in which signals, the smallest correlation of a match, and how far a
// shape may be stretched or squeezed in time.
type ShapeSettings struct {
	Enabled        bool    `json:"enabled"`
	Light          bool    `json:"light"`
	S9705          bool    `json:"s9705"`
	MinCorrelation float64 `json:"min_correlation"`
	MaxStretch     float64 `json:"max_stretch"`
}

// defaultSettings: centred filters, rejection as in the terminal apps (10 x
// noise sd from a 1 s local median, noise sd over 10 s), one 1 s moving
// average, 20 s timed averages, stable when the drift over the timed length
// is below 1 noise sd, heatmap off with a 5 % CV flag, 2 min view; manual
// timed averages, with automatic acquisition set to 3 reads, no settle time
// and no break; both sensors on the graph, the S9705 over a 10 s gate, with
// the LED on-spans;
// Processed traces off, as the rate of change by a 10 s trailing slope per
// minute; periodic ADC
// temperature readings off, every minute when turned on; the LED cycle with
// blue and red on for 1 s each; event detection off, for both signals when
// on, with a 5 noise sd smallest step, a 10 s plateau, changes of up to
// 120 s and a match tolerance of 3; shape detection off, for both signals
// when on, from a correlation of 0.9, stretched up to 1.5 times either way.
func defaultSettings() AppSettings {
	return AppSettings{
		Processing: ProcessingSettings{
			Alignment: AlignCentred,
			Rejection: RejectionSettings{Mode: RejectNoise, BaselineSeconds: 1, NoiseSeconds: 10, NoiseK: 10,
				LevelK: 1.5},
			Stages: []Stage{defaultStage(StageMean)},
		},
		TimedSeconds:  20,
		StabilityK:    1,
		CVFlagPercent: 5,
		SpanSeconds:   120,
		ShowRaw:       true,
		ShowRejected:  true,
		ShowProcessed: true,
		ShowTimed:     true,
		ShowMinMax:    true,
		ShowDetector:  true,
		ShowS9705:     true,
		S9705GateSec:  10,
		ShowLEDs:      true,
		Derived: DerivedSettings{Kind: DerivedRate, Method: RateTrailing, WindowSeconds: 10,
			Unit: RatePerMinute},
		PeriodicTempSeconds: 60,
		AutoReads:           3,
		LEDBlueSeconds:      1,
		LEDRedSeconds:       1,
		Events: EventSettings{Light: true, S9705: true, MinStep: 5, PlateauSeconds: 10, MaxTransitionSeconds: 120,
			MatchTolerance: 3},
		Shapes: ShapeSettings{Light: true, S9705: true, MinCorrelation: 0.9, MaxStretch: 1.5},
	}
}

// settingsPath is the settings file in the data folder.
func settingsPath(directory string) string {
	return filepath.Join(directory, "universal_settings.json")
}

// loadSettings reads the settings file; a missing or unreadable file gives
// the defaults, and fields missing from the file keep their defaults.
func loadSettings(directory string) AppSettings {
	settings := defaultSettings()
	data, err := os.ReadFile(settingsPath(directory))
	if err != nil {
		return settings
	}
	if json.Unmarshal(data, &settings) != nil {
		return defaultSettings()
	}
	return settings
}

// saveSettings writes the settings file, creating the data folder if needed.
func saveSettings(directory string, settings AppSettings) {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return
	}
	if os.MkdirAll(directory, 0o755) == nil {
		os.WriteFile(settingsPath(directory), data, 0o644)
	}
}

// Value ladders for the stepper controls: each press moves to the next value.
var (
	ladderWindowSeconds = []float64{0.15, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 10, 15, 20, 30, 60, 120, 300}
	ladderNoiseSeconds  = []float64{2, 5, 10, 20, 30, 60, 120, 300}
	ladderTauSeconds    = []float64{0.1, 0.2, 0.5, 1, 2, 3, 5, 10, 20, 30, 60, 120, 300}
	ladderBlockSeconds  = []float64{0.5, 1, 2, 5, 10, 15, 20, 30, 60, 120, 300, 600}
	ladderCutoffHz      = []float64{0.002, 0.005, 0.01, 0.02, 0.05, 0.1, 0.2, 0.5, 1, 2, 5, 9}
	ladderButterOrder   = []float64{2, 4, 6}
	ladderPolyOrder     = []float64{0, 1, 2, 3, 4, 5}
	ladderSavGolSeconds = []float64{0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 10, 15, 20, 30, 60}
	ladderNoiseK        = []float64{1, 1.5, 2, 2.5, 3, 3.5, 4, 4.5, 5, 6, 7, 8, 9, 10, 12, 15, 20, 30, 50}
	ladderLevelK        = []float64{1.02, 1.05, 1.1, 1.15, 1.2, 1.25, 1.3, 1.5, 1.75, 2, 2.5, 3, 5, 10}
	ladderCVFlagPercent = []float64{0.5, 1, 2, 3, 5, 10, 20, 50}
	ladderStabilityK    = []float64{0.1, 0.2, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 10}
	ladderTimedSeconds  = []float64{1, 2, 5, 10, 15, 20, 30, 45, 60, 90, 120, 180, 300, 600, 900, 1200, 1800, 3600}
	ladderSpanSeconds   = []float64{10, 30, 60, 120, 300, 600, 1800, 3600, 7200, 0}
	ladderGateSeconds   = []float64{1, 2, 5, 10, 20, 60}
	ladderDelaySeconds  = []float64{0, 1, 2, 5, 10, 15, 20, 30, 45, 60, 90, 120, 180, 300, 600}
	ladderReadCount     = []float64{1, 2, 3, 4, 5, 6, 8, 10, 15, 20, 30, 50}
	ladderTempInterval  = []float64{10, 30, 60, 120, 300, 600, 900, 1800, 3600}
	ladderLEDSeconds    = []float64{0.1, 0.2, 0.5, 1, 2, 5, 10, 20, 30, 60}
	ladderEventStep     = []float64{2, 3, 4, 5, 6, 8, 10, 15, 20, 30, 50}
	ladderPlateau       = []float64{2, 5, 10, 15, 20, 30, 60, 120}
	ladderTransition    = []float64{5, 10, 20, 30, 60, 120, 300, 600, 1200}
	ladderMatchTol      = []float64{1, 1.5, 2, 2.5, 3, 4, 5, 8}
	ladderCorrelation   = []float64{0.7, 0.75, 0.8, 0.85, 0.9, 0.93, 0.95, 0.97, 0.98, 0.99}
	ladderStretch       = []float64{1, 1.1, 1.25, 1.5, 2, 3}
)

// stepLadder returns the ladder value after (direction +1) or before (-1)
// value. A value on a rung moves by one rung (so the span ladder can end in
// 0 = all); a value between rungs moves to the nearest rung in that direction.
func stepLadder(ladder []float64, value float64, direction int) float64 {
	for index, rung := range ladder {
		if rung == value {
			return ladder[min(max(index+direction, 0), len(ladder)-1)]
		}
	}
	if direction > 0 {
		for _, rung := range ladder {
			if rung > value {
				return rung
			}
		}
		return ladder[len(ladder)-1]
	}
	for index := len(ladder) - 1; index >= 0; index-- {
		if ladder[index] < value {
			return ladder[index]
		}
	}
	return ladder[0]
}
