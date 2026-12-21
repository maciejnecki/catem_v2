// CATEM universal: desktop app (Mac and Windows) for the Pico 2 recorder
// (apps/catem_pico). The Pico only acquires: in its continuous mode it streams
// every raw conversion. All processing happens here: sample rejection, an
// ordered chain of filters, and timed averages, drawn on a live graph. Every
// conversion is saved to raw_<start>_<test>.csv and every timed average to
// timed_<start>_<test>.csv in the data folder (default
// ~/Documents/catem_runs, or the first command-line argument); the test name
// is asked for before each acquisition. Live View streams and
// processes the same way but saves nothing. Open trace loads a saved raw CSV
// back into the graph to review it with the processing settings.
//
// With the combined heater + optical firmware (CATEM_Heater_Optical) the
// board also runs the block heater: the Heater tab shows its console and
// takes commands, the Settings tab sets its setpoint, hold time and block,
// and Start Cycle records one whole heat-and-hold test (heater.go).
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gioui.org/app"
	"gioui.org/font/gofont"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget/material"
	"gioui.org/x/explorer"
)

// App is the whole application state; it is only touched from the window
// goroutine. The Pico link queues events that each frame drains.
type App struct {
	window    *app.Window
	theme     *material.Theme
	directory string
	settings  AppSettings
	dirty     bool
	widgets   *controls

	pico        *Pico
	link        commandSender
	connected   bool
	simulating  bool
	bluetooth   bool
	liveView    bool
	port        string
	picoState   string
	picoVersion string
	message     string

	session    Session
	processor  Processor
	graph      Graph
	s9705Trace s9705Trace
	stability  Stability
	auto       *AutoRun

	toolbarHeight   int
	showDiagnostics bool
	diagnostics     Diagnostics
	diagnosticsTime time.Time

	explorer     *explorer.Explorer
	openingTrace bool
	openedTraces chan openedTrace

	stopRequested    time.Time
	lastPeriodicTemp time.Time
	ledCycle         ledCycle

	// The heater (combined firmware only): its last @hs and @cfg, the cycle
	// whose files are open, a "cycle" sent and not yet answered (its test
	// name), and the console with its daily log
	heater            HeaterStatus
	heaterKnown       bool
	boardConfig       BoardConfig
	cycleActive       bool
	pendingCycle      string
	pendingCycleSince time.Time
	outputs           BoardOutputs
	outputsKnown      bool
	profiles          []BoardProfile
	console           Console
	consoleLog        *ConsoleLog

	// A newer release found at startup and its download (update.go)
	updater appUpdater

	// The latest firmware release for the ESP board and its flash (firmware.go)
	firmware firmwareUpdater

	// Sigmoid events: the trained model, the live detectors and the
	// training mode with its cached fit of the selection (events.go,
	// events_ui.go)
	eventModel     EventModel
	eventDetection eventDetection
	training       bool
	trainingFit    trainingFit

	// Arbitrary shapes: the trained model and the live detectors; the
	// detector config export / import with its file dialog's outcome
	// (shapes.go, shapes_ui.go, detectorconfig.go)
	shapeModel            ShapeModel
	shapeDetection        shapeDetection
	detectorConfigBusy    bool
	detectorConfigResults chan detectorConfigResult
}

// openedTrace is the outcome of the Open trace file dialog: the session read
// from the chosen file, or why there is none.
type openedTrace struct {
	session *Session
	err     error
}

func main() {
	directory := filepath.Join(homeDirectory(), "Documents", "catem_runs")
	if len(os.Args) > 1 {
		directory = os.Args[1]
	}
	go func() {
		window := new(app.Window)
		window.Option(app.Title("CATEM universal"), app.Size(unit.Dp(1440), unit.Dp(900)),
			app.MinSize(unit.Dp(1000), unit.Dp(640)))
		application := newApp(window, directory)
		application.run()
		os.Exit(0)
	}()
	app.Main()
}

// homeDirectory is the user's home folder, or the working folder if unknown.
func homeDirectory() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return home
}

// newApp loads the settings and starts the Pico link.
func newApp(window *app.Window, directory string) *App {
	theme := material.NewTheme()
	theme.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	theme.Palette.ContrastBg = colourProcessed
	settings := loadSettings(directory)
	application := &App{
		window:       window,
		theme:        theme,
		directory:    directory,
		settings:     settings,
		widgets:      newControls(settings),
		graph:        Graph{Follow: true},
		picoState:    "unknown",
		explorer:     explorer.NewExplorer(window),
		openedTraces: make(chan openedTrace, 1),
		updater:      newAppUpdater(),
		firmware:     newFirmwareUpdater(),
		eventModel:   loadEventModel(directory),
		shapeModel:   loadShapeModel(directory),

		detectorConfigResults: make(chan detectorConfigResult, 1),
	}
	application.pico = NewPico(window.Invalidate)
	application.link = application.pico
	application.consoleLog = NewConsoleLog(directory)
	application.startUpdateCheck()
	return application
}

// run is the window event loop.
func (application *App) run() {
	var ops op.Ops
	for {
		received := application.window.Event()
		application.explorer.ListenEvents(received)
		switch received := received.(type) {
		case app.DestroyEvent:
			application.shutdown()
			return
		case app.FrameEvent:
			gtx := app.NewContext(&ops, received)
			application.update()
			application.layoutWindow(gtx)
			if application.dirty {
				application.dirty = false
				saveSettings(application.directory, application.settings)
				application.update()
				application.window.Invalidate()
			}
			received.Frame(gtx.Ops)
		}
	}
}

// update applies the Pico events and brings processing, the timed average
// and the event and shape detection up to date.
func (application *App) update() {
	for _, event := range application.pico.Drain() {
		application.handlePicoEvent(event)
	}
	application.receiveTrace()
	application.receiveDetectorConfig()
	application.receiveUpdate()
	application.receiveFirmware()
	now := time.Now()
	application.checkPendingCycle(now)
	application.consoleLog.FlushIfDue(now)
	application.processor.Update(application.session.Raw, application.settings.Processing)
	application.stability = Stability{}
	if application.session.Active {
		application.session.UpdateTimed(&application.processor, application.settings.Processing)
		result := application.processor.result
		application.stability = assessStability(result.kept, result.processed,
			secondsToSamples(application.settings.TimedSeconds), application.settings.StabilityK)
	}
	application.stepEventDetection()
	application.stepShapeDetection()
	application.stepAuto()
	application.stepPeriodicTemp()
	application.stepStop()
	application.stepLEDCycle(now)
}

// stepPeriodicTemp asks for an ADC temperature reading every
// PeriodicTempSeconds while recording with periodic readings on, counted
// from the start of the recording.
func (application *App) stepPeriodicTemp() {
	settings := application.settings
	if !application.recording() || !settings.PeriodicTemp {
		application.lastPeriodicTemp = time.Time{}
		return
	}
	now := time.Now()
	if application.lastPeriodicTemp.IsZero() {
		application.lastPeriodicTemp = now
		return
	}
	if now.Sub(application.lastPeriodicTemp).Seconds() < settings.PeriodicTempSeconds {
		return
	}
	application.lastPeriodicTemp = now
	if application.session.RequestTemp() {
		application.link.Send("temp")
	}
}

// requestStop asks for the ADC temperature of the stop mark; stepStop stops
// once the mark is written or after tempWait without the reading.
func (application *App) requestStop() {
	if !application.stopRequested.IsZero() {
		return
	}
	if application.session.RequestStop() {
		application.link.Send("temp")
	}
	application.stopRequested = time.Now()
	time.AfterFunc(tempWait, application.window.Invalidate)
}

// stepStop finishes a requested stop when its mark is written, the wait is
// over or the session already ended.
func (application *App) stepStop() {
	if application.stopRequested.IsZero() {
		return
	}
	session := &application.session
	if session.StopReady() || time.Since(application.stopRequested) >= tempWait || !session.Active {
		application.stopSession()
	}
}

// stepAuto advances a running automatic acquisition. One started from the
// test-name dialog stops the acquisition after its last read.
func (application *App) stepAuto() {
	run := application.auto
	if run == nil {
		return
	}
	if !application.session.Active {
		application.auto = nil
		return
	}
	if !run.Step(&application.session, application.stability.Stable) {
		return
	}
	application.auto = nil
	application.message = fmt.Sprintf("Automatic acquisition done: %d reads.", run.Reads)
	if run.StopWhenDone {
		application.requestStop()
	}
}

// startAuto begins an automatic acquisition with the timed-average settings
// (the timed Length is each read's length) when acquiring and no timed
// average or automatic acquisition is running. Its settings go into the
// timed CSV header.
func (application *App) startAuto(stopWhenDone bool) {
	session := &application.session
	if !session.Active || session.Pending != nil || application.auto != nil {
		return
	}
	settings := application.settings
	application.auto = &AutoRun{SettleSeconds: settings.AutoSettleSeconds, LengthSeconds: settings.TimedSeconds,
		BreakSeconds: settings.AutoBreakSeconds, Reads: settings.AutoReads, StopWhenDone: stopWhenDone}
	session.AddTimedComment(application.auto.HeaderComment(time.Now().Format("2006-01-02 15:04:05")))
}

// cancelTimed cancels the running timed average and any automatic acquisition.
func (application *App) cancelTimed() {
	application.session.Pending = nil
	application.auto = nil
}

// handlePicoEvent reacts to one event from the link. On (re)connection the
// Pico's state decides: an acquisition in progress resumes streaming; a
// stream nobody asked for is stopped.
func (application *App) handlePicoEvent(event PicoEvent) {
	session := &application.session
	switch event.Kind {
	case "connected":
		application.connected, application.port = true, event.Port
		application.message = ""
		if event.Port != simulationPort && application.simulating {
			application.simulating = false
			application.pico.SetSimulation(false)
		}
		application.firmwareBoardConnected()
	case "disconnected":
		application.connected = false
		application.heaterKnown, application.outputsKnown = false, false
		application.picoState = "disconnected"
		if application.message == checkRunningMessage {
			application.message = "ADC check: the sensor disconnected before replying."
		}
		if session.Active {
			application.message = "Sensor disconnected (" + event.Text + "); reconnecting, acquisition continues."
		}
	case "state":
		application.picoState, application.picoVersion = event.State, event.Version
		switch {
		case session.Active && event.State == "idle" && application.cycleActive:
			application.endCycleSession("the board finished it while disconnected")
		case session.Active && event.State == "idle":
			application.send("cont")
		case !session.Active && event.State == "cont":
			application.send(application.opticalStop())
			application.picoState = "idle"
		}
		if application.heaterFirmware() {
			application.refreshBoard()
		}
	case "temp":
		if session.Active {
			session.SetTemp(event.Temp)
		}
	case "rtd":
		if session.Active {
			session.SetRTD(event.Temp, event.Text)
		}
	case "count":
		if session.Active {
			session.SetS9705Count(event.Sample, event.Count)
		}
	case "sample":
		if session.Active {
			application.picoState = "cont"
			session.LED = application.ledState()
			session.AddSample(event.Sample, event.Code, event.Flag)
		}
	case "status":
		if session.Active {
			session.Gaps, session.Timeouts, session.Dropped = event.Gaps, event.Timeouts, event.Dropped
		}
	case "error":
		if application.cycleRefusal(event.Text) {
			return
		}
		if strings.HasPrefix(event.Text, "@err,busy") && session.Active && !application.cycleActive {
			session.Stop()
		}
		application.message = "Sensor: " + event.Text
	case "check":
		application.message = event.Text
	case "console":
		application.addConsole(false, event.Text)
	case "hs":
		application.handleHeaterStatus(event.Heater)
	case "cfg":
		application.boardConfig = event.Config
		application.widgets.board.Receive(event.Config)
	case "cycle":
		application.handleCycleEvent(event)
	case "outputs":
		application.outputs, application.outputsKnown = event.Outputs, true
	case "profiles":
		application.profiles = event.Profiles
	}
}

// checkRunningMessage shows while the Pico runs its ADC check.
const checkRunningMessage = "ADC check running ..."

// checkADC asks the Pico for its ADC self-test; the reply is shown in the
// message line. Only while connected to a real Pico with nothing running.
func (application *App) checkADC() {
	if !application.canCheckADC() {
		return
	}
	application.message = checkRunningMessage
	application.send("check")
}

// canCheckADC reports whether the ADC check can run now.
func (application *App) canCheckADC() bool {
	return application.connected && !application.simulating && !application.session.Active
}

// toggleSession stops an acquisition (aborts a cycle), or asks for the test
// name to start one (from Live View too, which then switches to recording).
func (application *App) toggleSession() {
	if application.cycleActive {
		application.abortCycle()
		return
	}
	if application.recording() {
		application.requestStop()
		return
	}
	if !application.connected {
		application.message = "Connect the sensor first."
		return
	}
	application.openNameDialog()
}

// stopSession stops the Pico's stream (a cycle: aborts it), closes the files
// and ends any automatic acquisition, at once (requestStop first takes the
// stop's ADC temperature).
func (application *App) stopSession() {
	application.stopRequested = time.Time{}
	if application.cycleActive {
		application.send("cycle abort")
		application.cycleActive = false
	} else {
		application.send(application.opticalStop())
	}
	application.session.Stop()
	application.picoState = "idle"
	application.auto = nil
}

// toggleLiveView stops a running Live View, or starts one when nothing is
// running.
func (application *App) toggleLiveView() {
	if application.liveViewing() {
		application.requestStop()
		return
	}
	if !application.session.Active {
		application.startSession("", true)
	}
}

// liveViewing reports whether the running session is a Live View: streamed
// and processed like an acquisition, but nothing is saved.
func (application *App) liveViewing() bool {
	return application.session.Active && application.liveView
}

// recording reports whether a recording acquisition (not a Live View) runs.
func (application *App) recording() bool {
	return application.session.Active && !application.liveView
}

// sessionDirectory is where a new session's files go: nowhere ("") in
// simulation or Live View.
func (application *App) sessionDirectory() string {
	if application.simulating || application.liveView {
		return ""
	}
	return application.directory
}

// startSession starts an acquisition whose files are named testName, or a
// Live View (live true), and reports whether it started. Nothing is saved in
// simulation or Live View.
func (application *App) startSession(testName string, live bool) bool {
	if !application.connected {
		application.message = "Connect the sensor first."
		return false
	}
	application.liveView = live
	if err := application.session.Start(application.sessionDirectory(), testName); err != nil {
		application.message = err.Error()
		return false
	}
	application.message = ""
	application.processor = Processor{}
	application.graph.Follow = true
	application.send("cont")
	return true
}

// recordFromLiveView turns a running Live View into a recording with files
// named testName, while the Pico keeps streaming: the table and the graph
// start again and a running automatic acquisition ends. It reports whether
// the recording started.
func (application *App) recordFromLiveView(testName string) bool {
	if !application.liveViewing() {
		return false
	}
	application.auto = nil
	application.liveView = false
	if err := application.session.Restart(application.sessionDirectory(), testName); err != nil {
		application.message = err.Error()
		return false
	}
	application.link.Send("temp")
	application.message = ""
	application.resetView()
	return true
}

// resetView starts the processing, the graph (without a selection) and the
// results table again for a new session's data.
func (application *App) resetView() {
	application.processor = Processor{}
	application.graph.Follow = true
	application.graph.HasSelection = false
	application.graph.RefitY()
	widgets := application.widgets
	widgets.resultsShown, widgets.resultRows = 0, nil
	widgets.resultsList.Position = layout.Position{}
}

// openTrace shows the OS file dialog for a saved raw CSV when nothing is
// acquiring and no dialog is already open. The dialog blocks, so it and the
// reading of the file run on their own goroutine; receiveTrace takes the
// outcome on the window goroutine.
func (application *App) openTrace() {
	if application.session.Active || application.openingTrace {
		return
	}
	application.openingTrace = true
	go func() {
		file, err := application.explorer.ChooseFile(".csv")
		outcome := openedTrace{err: err}
		if err == nil {
			path := "opened trace"
			if osFile, isOSFile := file.(*os.File); isOSFile {
				path = osFile.Name()
			}
			outcome.session, outcome.err = readRawTrace(file, path)
			file.Close()
		}
		application.openedTraces <- outcome
		application.window.Invalidate()
	}()
}

// receiveTrace shows a trace the file dialog opened, unless an acquisition
// started meanwhile; a cancelled dialog changes nothing.
func (application *App) receiveTrace() {
	select {
	case outcome := <-application.openedTraces:
		application.openingTrace = false
		switch {
		case errors.Is(outcome.err, explorer.ErrUserDecline):
		case outcome.err != nil:
			application.message = "Cannot open the trace: " + outcome.err.Error()
		case application.session.Active:
			application.message = "The trace was not opened: an acquisition is running."
		default:
			application.session = *outcome.session
			application.message = ""
			application.auto = nil
			application.resetView()
		}
	default:
	}
}

// openNameDialog asks for the test name before a new acquisition.
func (application *App) openNameDialog() {
	widgets := application.widgets
	widgets.dialogCycle = false
	widgets.dialogOpen, widgets.dialogFocus = true, true
}

// confirmNameDialog starts the acquisition (from Live View, a switch to
// recording) under the typed test name, then, if ticked, an automatic
// acquisition that stops the acquisition when done. Nothing happens without
// a usable name.
func (application *App) confirmNameDialog() {
	widgets := application.widgets
	testName := sanitiseTestName(widgets.testName.Text())
	if !widgets.dialogOpen || testName == "" {
		return
	}
	widgets.dialogOpen = false
	if widgets.dialogCycle {
		application.requestCycle(testName)
		return
	}
	started := false
	if application.liveViewing() {
		started = application.recordFromLiveView(testName)
	} else {
		started = application.startSession(testName, false)
	}
	if started && widgets.dialogAuto.Value {
		application.startAuto(true)
	}
}

// startTimed begins a timed average, or in auto mode an automatic
// acquisition, when acquiring and neither is running.
func (application *App) startTimed() {
	if application.settings.AutoMode {
		application.startAuto(false)
		return
	}
	session := &application.session
	if session.Active && session.Pending == nil && application.auto == nil {
		session.StartTimed(application.settings.TimedSeconds)
	}
}

// placeFlag marks an event with the User Flag text while recording.
func (application *App) placeFlag() {
	if application.recording() {
		if application.session.AddFlag(strings.TrimSpace(application.widgets.flagText.Text())) {
			application.link.Send("temp")
		}
	}
}

// toggleSimulation turns the simulated Pico on, only while no Pico is
// connected, or off, ending any simulated acquisition first.
func (application *App) toggleSimulation() {
	if application.simulating {
		if application.session.Active {
			application.stopSession()
		}
		application.simulating = false
		application.pico.SetSimulation(false)
		return
	}
	if application.connected {
		return
	}
	application.simulating = true
	application.message = ""
	application.pico.SetSimulation(true)
}

// toggleBluetooth ends the Bluetooth link, stopping any acquisition on it,
// or, with no sensor on USB and no simulation, starts searching for a CATEM
// board over Bluetooth.
func (application *App) toggleBluetooth() {
	if application.bluetooth {
		if application.session.Active {
			application.stopSession()
		}
		application.bluetooth = false
		application.pico.SetBluetooth(false)
		return
	}
	if application.connected || application.simulating {
		return
	}
	application.bluetooth = true
	application.message = ""
	application.pico.SetBluetooth(true)
}

// shutdown stops the Pico's stream and closes the files when the window
// closes. A cycle keeps running on the board: its heater finishes the hold
// on its own; only the recording ends.
func (application *App) shutdown() {
	if application.session.Active {
		if !application.cycleActive {
			application.send(application.opticalStop())
			time.Sleep(300 * time.Millisecond)
		}
		application.session.Stop()
	}
	application.consoleLog.Close()
	saveSettings(application.directory, application.settings)
}
