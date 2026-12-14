package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// recorder takes the commands the app sends to the board.
type recorder struct {
	sent []string
}

func (link *recorder) Send(command string) bool {
	link.sent = append(link.sent, command)
	return true
}

// cycleBench is an app connected to a board with the given firmware
// version, saving into a temporary folder.
func cycleBench(test *testing.T, version string) (*App, *recorder) {
	test.Helper()
	directory := test.TempDir()
	link := &recorder{}
	settings := defaultSettings()
	application := &App{
		directory:   directory,
		settings:    settings,
		widgets:     newControls(settings),
		link:        link,
		connected:   true,
		picoVersion: version,
		picoState:   "idle",
		consoleLog:  NewConsoleLog(directory),
	}
	test.Cleanup(application.consoleLog.Close)
	return application, link
}

// receive feeds the app one line as the board sends it.
func receive(test *testing.T, application *App, line string) {
	test.Helper()
	event, ok := parseLine(line)
	if !ok {
		test.Fatalf("parseLine(%q) failed", line)
	}
	application.handlePicoEvent(event)
}

// rawFiles lists the raw CSV files in the app's data folder.
func rawFiles(test *testing.T, application *App) []string {
	test.Helper()
	files, err := filepath.Glob(filepath.Join(application.directory, "raw_*.csv"))
	if err != nil {
		test.Fatal(err)
	}
	return files
}

// expectSlot checks the Calibrate / Start Cycle / Abort button.
func expectSlot(test *testing.T, application *App, want cycleSlot, wantEnabled bool) {
	test.Helper()
	if slot, enabled := application.cycleButton(); slot != want || enabled != wantEnabled {
		test.Fatalf("cycleButton() = %v, %v; want %v, %v", slot, enabled, want, wantEnabled)
	}
}

const (
	idleCalibrated   = "@hs,IDLE,21.000,37.00,1,1,0,0,-,0,1800,0,"
	idleUncalibrated = "@hs,IDLE,21.000,37.00,1,0,0,0,-,0,1800,0,"
)

// A cycle records from @cycle,start to @cycle,end,complete; the app sends
// nothing to stop the stream, the board has stopped it.
func TestCycleComplete(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	receive(test, application, idleCalibrated)
	expectSlot(test, application, slotStartCycle, true)

	application.requestCycle("run1")
	if !slices.Equal(link.sent, []string{"cycle"}) {
		test.Fatalf("sent %q, want [cycle]", link.sent)
	}
	if files := rawFiles(test, application); len(files) != 0 {
		test.Fatalf("files before the board confirmed: %v", files)
	}
	expectSlot(test, application, slotStartCycle, false)

	receive(test, application, "@cycle,start")
	if !application.session.Active || !application.cycleActive {
		test.Fatal("the recording did not start on @cycle,start")
	}
	expectSlot(test, application, slotAbortCycle, true)
	receive(test, application, "@temp,24.00")
	for sample := range 40 {
		receive(test, application, "@v,"+strconv.Itoa(sample)+",1000,-")
	}

	receive(test, application, "@cycle,end,complete")
	if application.session.Active || application.cycleActive {
		test.Fatal("the files are still open after @cycle,end")
	}
	if !slices.Equal(link.sent, []string{"cycle"}) {
		test.Errorf("sent %q after the cycle ended, want only [cycle]", link.sent)
	}
	if !strings.Contains(application.message, "hold complete") {
		test.Errorf("message %q", application.message)
	}
	files := rawFiles(test, application)
	if len(files) != 1 || !strings.Contains(files[0], "_run1.csv") {
		test.Fatalf("raw files %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		test.Fatal(err)
	}
	if rows := strings.Count(string(data), ",1000,"); rows != 40 {
		test.Errorf("%d sample rows saved, want 40", rows)
	}
}

// Abort cycle asks the board; the files close when it confirms.
func TestCycleAbort(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	receive(test, application, idleCalibrated)
	application.requestCycle("run2")
	receive(test, application, "@cycle,start")

	application.toggleSession()
	if link.sent[len(link.sent)-1] != "cycle abort" {
		test.Fatalf("sent %q, want cycle abort last", link.sent)
	}
	if !application.session.Active {
		test.Fatal("closed before the board confirmed the abort")
	}
	receive(test, application, "@cycle,end,abort")
	if application.session.Active || application.cycleActive {
		test.Fatal("still recording after @cycle,end,abort")
	}
}

// A heater FAULT ends the cycle and its recording.
func TestCycleFault(test *testing.T) {
	application, _ := cycleBench(test, "3.0.0+heater")
	receive(test, application, idleCalibrated)
	application.requestCycle("run3")
	receive(test, application, "@cycle,start")
	receive(test, application, "@cycle,end,fault")
	if application.session.Active || !strings.Contains(application.message, "FAULT") {
		test.Fatalf("active %v, message %q", application.session.Active, application.message)
	}
}

// Refusals leave no files behind: not calibrated, or the stream running.
func TestCycleRefused(test *testing.T) {
	for _, reply := range []string{"@cycle,end,refused,uncalibrated", "@cycle,end,refused,start",
		"@err,busy,cont", "@err,busy,cycle"} {
		application, _ := cycleBench(test, "3.0.0+heater")
		receive(test, application, idleCalibrated)
		application.requestCycle("refused")
		receive(test, application, reply)
		if application.pendingCycle != "" || application.session.Active {
			test.Errorf("%s: pending %q, active %v", reply, application.pendingCycle, application.session.Active)
		}
		if files := rawFiles(test, application); len(files) != 0 {
			test.Errorf("%s: files %v", reply, files)
		}
		if !strings.HasPrefix(application.message, "Cycle not started") {
			test.Errorf("%s: message %q", reply, application.message)
		}
	}
}

// A "cycle" the board never answers is given up.
func TestCycleNoAnswer(test *testing.T) {
	application, _ := cycleBench(test, "3.0.0+heater")
	receive(test, application, idleCalibrated)
	application.requestCycle("silent")
	application.checkPendingCycle(time.Now())
	if application.pendingCycle == "" {
		test.Fatal("gave up at once")
	}
	application.checkPendingCycle(time.Now().Add(pendingCycleTimeout + time.Second))
	if application.pendingCycle != "" {
		test.Fatal("still waiting after the timeout")
	}
}

// Uncalibrated, the slot calibrates: the heater's plain start, no files;
// once the board reports calibrated it starts cycles.
func TestCalibrateSlot(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	receive(test, application, idleUncalibrated)
	expectSlot(test, application, slotCalibrate, true)

	application.pressCycleButton()
	if !application.widgets.confirmOpen {
		test.Fatal("no confirmation before calibrating")
	}
	application.confirm()
	if !slices.Equal(link.sent, []string{"start"}) {
		test.Fatalf("sent %q, want [start]", link.sent)
	}
	if application.session.Active || len(rawFiles(test, application)) != 0 {
		test.Fatal("calibration opened a recording")
	}

	receive(test, application, "@hs,PULSE,30.000,37.00,1,0,0,0,learn,0,1800,0,")
	expectSlot(test, application, slotCalibrate, false)
	receive(test, application, "@hs,WATCH,36.000,37.00,1,1,1,0,-,0,1800,0,")
	expectSlot(test, application, slotStartCycle, false)
	receive(test, application, idleCalibrated)
	expectSlot(test, application, slotStartCycle, true)
}

// The slot is hidden for older firmware, and a cycle started elsewhere
// shows as Abort cycle.
func TestCycleSlotOtherStates(test *testing.T) {
	application, _ := cycleBench(test, "2.0.0")
	expectSlot(test, application, slotHidden, false)

	application, _ = cycleBench(test, "3.0.0+heater")
	expectSlot(test, application, slotStartCycle, false)
	receive(test, application, "@hs,HOLD,37.000,37.00,1,1,0,1,fast,60,1800,0,")
	expectSlot(test, application, slotAbortCycle, true)
	if !strings.Contains(application.message, "without a recording here") {
		test.Errorf("message %q", application.message)
	}
}

// The optical stream stops with "ostop" on the combined firmware (where
// "stop" is the heater's) and with "stop" on older boards.
func TestOpticalStopCommand(test *testing.T) {
	for version, want := range map[string]string{"3.0.0+heater": "ostop", "2.0.0": "stop", "": "stop"} {
		application, link := cycleBench(test, version)
		if !application.startSession("plain", false) {
			test.Fatalf("%q: did not start", version)
		}
		application.stopSession()
		if !slices.Equal(link.sent, []string{"cont", want}) {
			test.Errorf("%q: sent %q, want [cont %s]", version, link.sent, want)
		}
	}
}

// On connecting to a streaming board with nothing recording, the stream is
// stopped with the right command, and the heater is asked for its status.
func TestConnectToStreamingBoard(test *testing.T) {
	application, link := cycleBench(test, "")
	receive(test, application, "@state,cont,3.0.0+heater")
	if !slices.Equal(link.sent, []string{"ostop", "hs", "cfg", "outs", "profs"}) {
		test.Errorf("sent %q", link.sent)
	}

	application, link = cycleBench(test, "")
	receive(test, application, "@state,cont,2.0.0")
	if !slices.Equal(link.sent, []string{"stop"}) {
		test.Errorf("old firmware: sent %q", link.sent)
	}
}

// A cycle that ended while the board was disconnected closes the files on
// reconnecting instead of restarting the stream.
func TestCycleEndedWhileDisconnected(test *testing.T) {
	application, link := cycleBench(test, "3.0.0+heater")
	receive(test, application, idleCalibrated)
	application.requestCycle("lost")
	receive(test, application, "@cycle,start")
	application.handlePicoEvent(PicoEvent{Kind: "disconnected", Text: "unplugged"})
	link.sent = nil
	receive(test, application, "@state,idle,3.0.0+heater")
	if application.session.Active || application.cycleActive {
		test.Fatal("still recording")
	}
	if slices.Contains(link.sent, "cont") {
		test.Errorf("restarted the stream: %q", link.sent)
	}
}

// Every console line also goes to the day's log file.
func TestConsoleLinesLogged(test *testing.T) {
	application, _ := cycleBench(test, "3.0.0+heater")
	application.send("status")
	receive(test, application, "@cycle,end,complete")
	application.handlePicoEvent(PicoEvent{Kind: "console", Text: "[CMD] stopped"})
	if count := len(application.console.Lines); count != 2 {
		test.Fatalf("%d console lines, want 2", count)
	}
	application.consoleLog.Close()
	data, err := os.ReadFile(filepath.Join(application.directory, "console", consoleLogName(time.Now())))
	if err != nil {
		test.Fatal(err)
	}
	if !strings.Contains(string(data), "> status\n") || !strings.Contains(string(data), "< [CMD] stopped\n") {
		test.Errorf("log:\n%s", data)
	}
}
