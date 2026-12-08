package main

import (
	"slices"
	"strings"
	"testing"
)

var testBoardConfig = BoardConfig{Setpoint: 37, Rref: 4293, MassG: 96.75, PReal: 92.5, HoldS: 1800,
	CalOffset: 0.716, ProfileID: 3, ProfileName: "block #3"}

// fieldIndex finds a setting by its command name.
func fieldIndex(test *testing.T, key string) int {
	test.Helper()
	for index, field := range boardFields {
		if field.key == key {
			return index
		}
	}
	test.Fatalf("no field %q", key)
	return -1
}

// @cfg fills the fields; a field the user changed keeps the typed text
// when the board reports again, the others follow the board.
func TestBoardFormReceive(test *testing.T) {
	var form BoardForm
	form.Receive(testBoardConfig)
	setpoint, hold := fieldIndex(test, "setpoint"), fieldIndex(test, "hold_s")
	if got := form.editors[setpoint].Text(); got != "37.00" {
		test.Fatalf("setpoint field %q", got)
	}
	if got := form.editors[hold].Text(); got != "1800" {
		test.Fatalf("hold field %q", got)
	}
	form.editors[setpoint].SetText("40")
	changed := testBoardConfig
	changed.Setpoint, changed.HoldS = 38, 1200
	form.Receive(changed)
	if got := form.editors[setpoint].Text(); got != "40" {
		test.Errorf("the typed setpoint was overwritten: %q", got)
	}
	if got := form.editors[hold].Text(); got != "1200" {
		test.Errorf("hold field %q, want the board's 1200", got)
	}
	form.Revert()
	if got := form.editors[setpoint].Text(); got != "38.00" {
		test.Errorf("after Revert: %q", got)
	}
}

// Apply sends one set per changed field, then save; an unchanged value
// typed differently (37 for 37.00) is not a change; a decimal comma counts.
func TestBoardFormCommands(test *testing.T) {
	var form BoardForm
	form.Receive(testBoardConfig)
	if commands, _, err := form.Commands(); err != nil || commands != nil {
		test.Fatalf("nothing changed: %q, %v", commands, err)
	}
	form.editors[fieldIndex(test, "setpoint")].SetText("37")
	form.editors[fieldIndex(test, "hold_s")].SetText("1200")
	form.editors[fieldIndex(test, "cal_offset")].SetText("0,5")
	commands, invalidates, err := form.Commands()
	if err != nil {
		test.Fatal(err)
	}
	want := []string{"set hold_s 1200", "set cal_offset 0.5", "save"}
	if !slices.Equal(commands, want) || invalidates {
		test.Errorf("commands %q invalidates %v; want %q false", commands, invalidates, want)
	}

	form.editors[fieldIndex(test, "mass_g")].SetText("81.44")
	if _, invalidates, _ := form.Commands(); !invalidates {
		test.Error("a new block mass must discard the calibration")
	}
}

// Invalid values are refused with the field's name; nothing is sent.
func TestBoardFormValidation(test *testing.T) {
	cases := map[string]string{
		"p_real":   "250",
		"rref":     "0",
		"mass_g":   "-1",
		"hold_s":   "12.5",
		"setpoint": "hot",
	}
	for key, text := range cases {
		var form BoardForm
		form.Receive(testBoardConfig)
		form.editors[fieldIndex(test, key)].SetText(text)
		commands, _, err := form.Commands()
		if err == nil || commands != nil {
			test.Errorf("%s = %q: commands %q, err %v", key, text, commands, err)
			continue
		}
		if !strings.Contains(err.Error(), boardFields[fieldIndex(test, key)].label) {
			test.Errorf("%s: error %q does not name the field", key, err)
		}
	}
}

// Apply runs only while the heater is idle; a new block mass asks first.
func TestApplyBoardSettings(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	receive(test, application, "@cfg,37.00,4293.00,96.75,92.50,1800,0.716,3,block #3")
	form := &application.widgets.board

	receive(test, application, "@hs,HOLD,37.000,37.00,1,1,0,0,fast,10,1800,0,")
	form.editors[fieldIndex(test, "setpoint")].SetText("40")
	application.applyBoardSettings()
	if len(link.sent) != 0 {
		test.Fatalf("sent %q while the heater runs", link.sent)
	}

	receive(test, application, idleCalibrated)
	application.applyBoardSettings()
	if !slices.Equal(link.sent, []string{"set setpoint 40", "save"}) {
		test.Fatalf("sent %q", link.sent)
	}

	link.sent = nil
	form.editors[fieldIndex(test, "p_real")].SetText("90")
	application.applyBoardSettings()
	if len(link.sent) != 0 || !application.widgets.confirmOpen {
		test.Fatalf("p_real sent without asking: %q", link.sent)
	}
	application.confirm()
	if !slices.Contains(link.sent, "set p_real 90") || link.sent[len(link.sent)-1] != "save" {
		test.Errorf("after confirming: %q", link.sent)
	}
}
