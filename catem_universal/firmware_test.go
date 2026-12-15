package main

import (
	"testing"

	"github.com/creativeprojects/go-selfupdate"
)

// TestFirmwareNewerVersion compares a board's firmware version, which carries
// build metadata such as "+heater", with a firmware release version.
func TestFirmwareNewerVersion(test *testing.T) {
	cases := []struct {
		board, release string
		newer          bool
	}{
		{"3.0.0+heater", "3.0.1", true},
		{"3.0.1+heater", "3.0.1", false},
		{"3.0.2+heater", "3.0.1", false},
		{"2.1.0", "3.0.1", true},
		{"", "3.0.1", false},
	}
	for _, example := range cases {
		if got := newerVersion(example.board, example.release); got != example.newer {
			test.Errorf("newerVersion(%q, %q) = %v, want %v", example.board, example.release, got, example.newer)
		}
	}
}

// TestFirmwareOffered offers a firmware update only for an older board
// connected over USB (not Bluetooth or the simulation), or after a failed
// flash; and allows it only while nothing runs and nothing is being
// written.
func TestFirmwareOffered(test *testing.T) {
	cases := []struct {
		name             string
		prepare          func(application *App)
		offered, allowed bool
	}{
		{"older board on USB", func(application *App) {}, true, true},
		{"no release found", func(application *App) { application.firmware.release = nil }, false, false},
		{"board up to date", func(application *App) { application.picoVersion = "3.0.1+heater" }, false, false},
		{"disconnected", func(application *App) { application.connected = false }, false, false},
		{"Bluetooth", func(application *App) { application.bluetooth = true }, false, false},
		{"simulation", func(application *App) { application.simulating = true }, false, false},
		{"failed flash, board silent", func(application *App) {
			application.connected = false
			application.firmware.retryPort = "/dev/cu.usbmodem1101"
		}, true, true},
		{"writing", func(application *App) { application.firmware.running = true }, true, false},
		{"acquisition", func(application *App) { application.session.Active = true }, true, false},
		{"heater holding", func(application *App) {
			application.heaterKnown = true
			application.heater.State = "HOLD"
		}, true, false},
	}
	for _, example := range cases {
		application := &App{firmware: newFirmwareUpdater(), connected: true, picoVersion: "3.0.0+heater"}
		application.firmware.release = &selfupdate.Release{}
		application.firmware.version = "3.0.1"
		example.prepare(application)
		if got := application.firmwareOffered(); got != example.offered {
			test.Errorf("%s: firmwareOffered() = %v, want %v", example.name, got, example.offered)
		}
		if got := application.canUpdateFirmware(); got != example.allowed {
			test.Errorf("%s: canUpdateFirmware() = %v, want %v", example.name, got, example.allowed)
		}
	}
}

// TestPicoPause lets go of the port at once when no USB port is open, and
// reports a port that stays open past the wait.
func TestPicoPause(test *testing.T) {
	pico := &Pico{}
	if !pico.Pause(true, 0) {
		test.Error("Pause with no open port: want true")
	}
	pico.usbOpen.Store(true)
	if pico.Pause(true, 0) {
		test.Error("Pause with the port held open: want false")
	}
	pico.Pause(false, 0)
	if pico.paused.Load() {
		test.Error("Pause(false) left the link paused")
	}
}
