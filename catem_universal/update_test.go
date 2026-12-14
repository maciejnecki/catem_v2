package main

import (
	"testing"

	"github.com/creativeprojects/go-selfupdate"
)

// TestNewerVersion compares versions as the startup check does; a build
// without a version number never sees an update.
func TestNewerVersion(test *testing.T) {
	cases := []struct {
		current, latest string
		newer           bool
	}{
		{"3.0.1", "3.1.0", true},
		{"3.0.1", "3.0.2", true},
		{"3.0.1", "v4.0.0", true},
		{"3.1.0", "3.1.0", false},
		{"3.1.0", "3.0.9", false},
		{"dev", "3.1.0", false},
		{"", "3.1.0", false},
		{"3.1.0", "nightly", false},
	}
	for _, example := range cases {
		if got := newerVersion(example.current, example.latest); got != example.newer {
			test.Errorf("newerVersion(%q, %q) = %v, want %v", example.current, example.latest, got, example.newer)
		}
	}
}

// TestCanUpdate offers the update only with a newer release, nothing
// downloading, and nothing running: no acquisition, auto run or cycle, and
// the heater idle.
func TestCanUpdate(test *testing.T) {
	cases := []struct {
		name    string
		prepare func(application *App)
		allowed bool
	}{
		{"idle, no heater firmware", func(application *App) {}, true},
		{"no newer release", func(application *App) { application.updater.release = nil }, false},
		{"downloading", func(application *App) { application.updater.running = true }, false},
		{"acquisition", func(application *App) { application.session.Active = true }, false},
		{"auto run", func(application *App) { application.auto = &AutoRun{} }, false},
		{"cycle running", func(application *App) { application.cycleActive = true }, false},
		{"cycle sent", func(application *App) { application.pendingCycle = "test" }, false},
		{"heater idle", func(application *App) {
			application.heaterKnown = true
			application.heater.State = "IDLE"
		}, true},
		{"heater holding", func(application *App) {
			application.heaterKnown = true
			application.heater.State = "HOLD"
		}, false},
		{"heater fitting", func(application *App) {
			application.heaterKnown = true
			application.heater.State = "WATCH"
			application.heater.Fitting = true
		}, false},
	}
	for _, example := range cases {
		application := &App{updater: newAppUpdater()}
		application.updater.release = &selfupdate.Release{}
		example.prepare(application)
		if got := application.canUpdate(); got != example.allowed {
			test.Errorf("%s: canUpdate() = %v, want %v", example.name, got, example.allowed)
		}
	}
}
