package main

import "testing"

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
	}
	for _, testCase := range cases {
		event, ok := parseLine(testCase.line)
		if ok != testCase.ok || event != testCase.want {
			test.Errorf("parseLine(%q) = %+v, %v; want %+v, %v", testCase.line, event, ok, testCase.want, testCase.ok)
		}
	}
}
