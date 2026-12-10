package main

import (
	"slices"
	"strings"
	"testing"
)

// outputIndex finds an output button by its command.
func outputIndex(test *testing.T, command string) int {
	test.Helper()
	for index, output := range boardOutputList {
		if output.command == command {
			return index
		}
	}
	test.Fatalf("no output %q", command)
	return -1
}

// The output buttons send an explicit on or off from the state in @out;
// before the first @out they send the plain toggle.
func TestToggleOutput(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	pump, red, blue := outputIndex(test, "pump"), outputIndex(test, "red"), outputIndex(test, "blue")

	application.toggleOutput(pump)
	receive(test, application, "@out,0,0,0,0")
	application.toggleOutput(pump)
	receive(test, application, "@out,1,0,0,0")
	application.toggleOutput(pump)
	application.toggleOutput(red)
	receive(test, application, "@out,1,0,0,60")
	application.toggleOutput(blue)
	application.toggleOutput(red)
	want := []string{"pump", "pump on", "pump off", "red on", "blue off", "red on"}
	if !slices.Equal(link.sent, want) {
		test.Errorf("sent %q\nwant %q", link.sent, want)
	}

	link.sent = nil
	application.handlePicoEvent(PicoEvent{Kind: "disconnected", Text: "unplugged"})
	application.toggleOutput(pump)
	if len(link.sent) != 0 {
		test.Errorf("sent %q while disconnected", link.sent)
	}
	if application.outputsKnown {
		test.Error("the outputs are still known after disconnecting")
	}
}

// Stop heater only while it heats or watches, Clear fault only in FAULT.
func TestControlCommands(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	press := func(command string) {
		test.Helper()
		for index, control := range controlCommands {
			if control.command == command {
				application.pressControl(index)
				return
			}
		}
		test.Fatalf("no control %q", command)
	}
	receive(test, application, idleCalibrated)
	press("stop")
	press("clearfault")
	press("status")
	receive(test, application, "@hs,HOLD,37.000,37.00,1,1,0,0,fast,10,1800,0,")
	press("stop")
	receive(test, application, "@hs,FAULT,90.000,37.00,1,1,0,0,-,0,1800,0,over temperature")
	press("stop")
	press("clearfault")
	want := []string{"status", "stop", "clearfault"}
	if !slices.Equal(link.sent, want) {
		test.Errorf("sent %q\nwant %q", link.sent, want)
	}
}

// A profile button asks first, then sends "profile <id>"; not while the
// heater runs, and nothing for the active profile.
func TestSelectProfile(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	receive(test, application, "@profiles,1,block #1,2,block #2,3,block #3")
	receive(test, application, "@cfg,37.00,4293.00,96.75,92.50,1800,0.716,3,block #3")
	if len(application.profiles) != 3 {
		test.Fatalf("profiles %v", application.profiles)
	}

	receive(test, application, "@hs,HOLD,37.000,37.00,1,1,0,0,fast,10,1800,0,")
	application.selectProfile(application.profiles[0])
	if application.widgets.confirmOpen || len(link.sent) != 0 {
		test.Fatalf("switching during a run: sent %q", link.sent)
	}

	receive(test, application, idleCalibrated)
	application.selectProfile(application.profiles[2])
	if application.widgets.confirmOpen {
		test.Fatal("asked to switch to the active profile")
	}
	application.selectProfile(application.profiles[1])
	if !application.widgets.confirmOpen || len(link.sent) != 0 {
		test.Fatalf("no question first: sent %q", link.sent)
	}
	application.confirm()
	if !slices.Equal(link.sent, []string{"profile 2"}) {
		test.Errorf("sent %q", link.sent)
	}
}

// The firmware has no manual heater any more: no button sends "heat".
func TestNoManualHeater(test *testing.T) {
	for _, control := range controlCommands {
		if strings.HasPrefix(control.command, "heat") {
			test.Errorf("control %q sends %q", control.caption, control.command)
		}
	}
	for _, output := range boardOutputList {
		if strings.HasPrefix(output.command, "heat") {
			test.Errorf("output %q", output.command)
		}
	}
}

// Cal 0.0 asks first, then sends "cal 0.0" and saves; never during a run.
func TestCalibrateZero(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	receive(test, application, "@hs,HOLD,37.000,37.00,1,1,0,0,fast,10,1800,0,")
	application.calibrateZero()
	if application.widgets.confirmOpen || len(link.sent) != 0 {
		test.Fatalf("zeroing during a run: sent %q", link.sent)
	}
	receive(test, application, idleCalibrated)
	application.calibrateZero()
	if !application.widgets.confirmOpen || len(link.sent) != 0 {
		test.Fatalf("no question first: sent %q", link.sent)
	}
	application.confirm()
	if want := []string{"cal 0.0", "save", "cfg"}; !slices.Equal(link.sent, want) {
		test.Errorf("sent %q\nwant %q", link.sent, want)
	}
}

// Calibrate asks first, then resets the model, saves and starts the learning
// run; never while the heater runs or fits.
func TestRecalibrate(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	receive(test, application, "@hs,HOLD,37.000,37.00,1,1,0,0,fast,10,1800,0,")
	application.recalibrate()
	if application.widgets.confirmOpen || len(link.sent) != 0 {
		test.Fatalf("calibrating during a run: sent %q", link.sent)
	}
	receive(test, application, "@hs,WATCH,30.000,37.00,1,1,1,0,-,0,1800,0,")
	application.recalibrate()
	if application.widgets.confirmOpen || len(link.sent) != 0 {
		test.Fatalf("calibrating during the loss-law fit: sent %q", link.sent)
	}
	receive(test, application, idleCalibrated)
	application.recalibrate()
	if !application.widgets.confirmOpen || len(link.sent) != 0 {
		test.Fatalf("no question first: sent %q", link.sent)
	}
	application.confirm()
	if want := []string{"reset", "save", "start"}; !slices.Equal(link.sent, want) {
		test.Errorf("sent %q\nwant %q", link.sent, want)
	}
}
