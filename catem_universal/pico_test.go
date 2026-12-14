package main

import (
	"reflect"
	"testing"
)

// The 2.0.0 protocol lines parse into events; malformed and pre-2.0.0
// sample and status lines are ignored.
func TestParseLine(test *testing.T) {
	cases := []struct {
		line string
		want PicoEvent
		ok   bool
	}{
		{"@v,12,-345,T", PicoEvent{Kind: "sample", Sample: 12, Code: -345, Flag: "T"}, true},
		{"@s,1,2,3", PicoEvent{Kind: "status", Gaps: 1, Timeouts: 2, Dropped: 3}, true},
		{"@state,cont,2.0.0", PicoEvent{Kind: "state", State: "cont", Version: "2.0.0"}, true},
		{"@temp,21.50", PicoEvent{Kind: "temp", Temp: 21.5}, true},
		{"@err,long", PicoEvent{Kind: "error", Text: "@err,long"}, true},
		{"@rtd,200,23.41,00", PicoEvent{Kind: "rtd", Sample: 200, Temp: 23.41, Text: "00"}, true},
		{"@check,00 00 00 00,01 04 50 02,PASS,21.30,20,0,50,51,1234.5,3.2,23.41,00,5.02", PicoEvent{Kind: "check",
			Text: "ADC check PASS · regs 01 04 50 02 (after reset 00 00 00 00) · 21.30 °C · 20 samples, " +
				"0 timeouts, dt 50–51 ms · mean 1234.5, sd 3.2 codes · mainboard RTD 23.41 °C · S9705 5.02 Hz"}, true},
		{"@check,00 00 00 00,01 04 50 02,PASS,21.30,20,0,50,51,1234.5,3.2,-242.02,84,0.00", PicoEvent{Kind: "check",
			Text: "ADC check PASS · regs 01 04 50 02 (after reset 00 00 00 00) · 21.30 °C · 20 samples, " +
				"0 timeouts, dt 50–51 ms · mean 1234.5, sd 3.2 codes · mainboard RTD fault 84 · S9705 0.00 Hz"}, true},
		{"@f,7,4294967295", PicoEvent{Kind: "count", Sample: 7, Count: 4294967295}, true},
		{"@f,7,4294967296", PicoEvent{}, false},
		{"@f,7", PicoEvent{}, false},
		{"@rtd,200,x,00", PicoEvent{}, false},
		{"@check,00 00 00 00,01 04 50 02,PASS,21.30,20,0,50,51,1234.5,3.2", PicoEvent{Kind: "check",
			Text: "ADC check PASS · regs 01 04 50 02 (after reset 00 00 00 00) · 21.30 °C · 20 samples, " +
				"0 timeouts, dt 50–51 ms · mean 1234.5, sd 3.2 codes"}, true},
		{"@v,c,12,-345", PicoEvent{}, false},
		{"@v,12,x,-", PicoEvent{}, false},
		{"@s,r,C,0,1000,0,20,0,0,0,0,0", PicoEvent{}, false},
		{"@check,PASS", PicoEvent{}, false},
		{"# event,1,2,aborted", PicoEvent{}, false},

		// Combined heater + optical firmware
		{"@state,idle,3.0.0+heater", PicoEvent{Kind: "state", State: "idle", Version: "3.0.0+heater"}, true},
		{"@hs,HOLD,37.012,37.00,1,1,0,1,fast,120,1800,0,", PicoEvent{Kind: "hs", Heater: HeaterStatus{
			State: "HOLD", Temp: 37.012, Setpoint: 37, SensorOK: true, Calibrated: true, Cycle: true,
			Run: "fast", HoldElapsed: 120, HoldS: 1800}}, true},
		{"@hs,FAULT,72.100,65.00,1,0,0,0,-,0,1800,3,over-temperature abort", PicoEvent{Kind: "hs",
			Heater: HeaterStatus{State: "FAULT", Temp: 72.1, Setpoint: 65, SensorOK: true, Run: "-", HoldS: 1800,
				Dropped: 3, Fault: "over-temperature abort"}}, true},
		{"@hs,WATCH,50.000,65.00,1,1,1,0,-,0,1800,0,", PicoEvent{Kind: "hs", Heater: HeaterStatus{
			State: "WATCH", Temp: 50, Setpoint: 65, SensorOK: true, Calibrated: true, Fitting: true, Run: "-",
			HoldS: 1800}}, true},
		{"@hs,IDLE,21.000,65.00,1,2,0,0,-,0,1800,0,", PicoEvent{}, false},
		{"@hs,IDLE,x,65.00,1,1,0,0,-,0,1800,0,", PicoEvent{}, false},
		{"@hs,IDLE,21.000,65.00,1,1,0,0,-,0,1800", PicoEvent{}, false},
		{"@cfg,37.00,4293.00,96.75,92.50,1800,0.716,3,block #3", PicoEvent{Kind: "cfg", Config: BoardConfig{
			Setpoint: 37, Rref: 4293, MassG: 96.75, PReal: 92.5, HoldS: 1800, CalOffset: 0.716, ProfileID: 3,
			ProfileName: "block #3"}}, true},
		{"@cfg,37.00,4293.00,96.75,92.50,1800,0.716,3", PicoEvent{}, false},
		{"@cfg,37.00,4293.00,heavy,92.50,1800,0.716,3,block #3", PicoEvent{}, false},
		{"@cycle,start", PicoEvent{Kind: "cycle", Text: "start"}, true},
		{"@cycle,end,complete", PicoEvent{Kind: "cycle", Text: "end", Reason: "complete"}, true},
		{"@cycle,end,refused,uncalibrated", PicoEvent{Kind: "cycle", Text: "end", Reason: "refused",
			Detail: "uncalibrated"}, true},
		{"@cycle,end", PicoEvent{}, false},
		{"@cycle,begin", PicoEvent{}, false},
		{"@err,busy,cycle", PicoEvent{Kind: "error", Text: "@err,busy,cycle"}, true},
		{"@out,1,0,0,80", PicoEvent{Kind: "outputs", Outputs: BoardOutputs{Pump: true, Blue: 80}}, true},
		{"@out,0,0,100,0", PicoEvent{Kind: "outputs", Outputs: BoardOutputs{Red: 100}}, true},
		{"@out,2,0,0,0", PicoEvent{}, false},
		{"@out,1,0,0", PicoEvent{}, false},
		{"@out,1,0,0,101", PicoEvent{}, false},
		{"@profiles,1,block #1,2,block #2", PicoEvent{Kind: "profiles", Profiles: []BoardProfile{
			{ID: 1, Name: "block #1"}, {ID: 2, Name: "block #2"}}}, true},
		{"@profiles,1,block #1,2", PicoEvent{}, false},
		{"@profiles", PicoEvent{}, false},
		{"@profiles,x,block", PicoEvent{}, false},
		{"[CMD] stopped", PicoEvent{}, false},
	}
	for _, testCase := range cases {
		event, ok := parseLine(testCase.line)
		if ok != testCase.ok || !reflect.DeepEqual(event, testCase.want) {
			test.Errorf("parseLine(%q) = %+v, %v; want %+v, %v", testCase.line, event, ok, testCase.want, testCase.ok)
		}
	}
}

// Only the sample stream stays out of the Heater tab's console.
func TestIsStreamLine(test *testing.T) {
	cases := map[string]bool{
		"@v,1,2,-":                   true,
		"@f,1,2":                     true,
		"@s,0,0,0":                   true,
		"@rtd,200,23.41,00":          true,
		"@temp,21.50":                false,
		"@state,cont,3.0.0+heater":   false,
		"@hs,IDLE,21,65,1,1,0,0,-,0": false,
		"@cycle,end,complete":        false,
		"[CMD] stopped":              false,
		"   8.0 s  T   21.000 degC":  false,
		"@value":                     false,
	}
	for line, want := range cases {
		if got := isStreamLine(line); got != want {
			test.Errorf("isStreamLine(%q) = %v, want %v", line, got, want)
		}
	}
}
