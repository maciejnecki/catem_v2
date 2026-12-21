package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
)

// The combined heater + optical firmware (esp_firmware) is every version from
// heaterMinimumVersion on; earlier ESP builds are obsolete (the firmware update
// is offered for them) and the Pico firmware is 2.x. With it the board also
// runs the block heater: "stop" is the heater's stop (the stream stops with
// "ostop"), "hs" and "cfg" report the heater, and "cycle" runs a whole test:
// the heater's start, hold and stop with the optical stream recorded over the
// same span.
var heaterMinimumVersion = semver.MustParse("3.2.1")

// HeaterStatus is the heater's @hs line.
type HeaterStatus struct {
	State       string // IDLE PULSE SETTLE HOLD FAULT WATCH PRESTART
	Temp        float64
	Setpoint    float64
	SensorOK    bool
	Calibrated  bool // the heater's model is learned: cycles may run
	Fitting     bool // WATCH after a calibration, fitting the loss law
	Cycle       bool
	Run         string // fast, learn or -
	HoldElapsed uint64 // s
	HoldS       uint64 // s, 0 = hold until stopped
	Dropped     uint64 // heater text lines the board could not send
	Fault       string
}

// BoardConfig is the heater's @cfg line: the settings of the Settings tab.
type BoardConfig struct {
	Setpoint    float64
	Rref        float64
	MassG       float64
	PReal       float64
	HoldS       float64
	CalOffset   float64
	ProfileID   int
	ProfileName string
}

// parseHeaterStatus reads @hs,state,T,setpoint,sensor_ok,calibrated,
// fitting,cycle,run,hold_elapsed,hold_s,dropped,fault.
func parseHeaterStatus(fields []string) (PicoEvent, bool) {
	if len(fields) < 13 {
		return PicoEvent{}, false
	}
	status := HeaterStatus{State: fields[1], Run: fields[8], Fault: strings.Join(fields[12:], ",")}
	var errs [7]error
	status.Temp, errs[0] = strconv.ParseFloat(fields[2], 64)
	status.Setpoint, errs[1] = strconv.ParseFloat(fields[3], 64)
	flags := []*bool{&status.SensorOK, &status.Calibrated, &status.Fitting, &status.Cycle}
	for index, flag := range flags {
		switch fields[4+index] {
		case "0":
		case "1":
			*flag = true
		default:
			return PicoEvent{}, false
		}
	}
	status.HoldElapsed, errs[2] = strconv.ParseUint(fields[9], 10, 64)
	status.HoldS, errs[3] = strconv.ParseUint(fields[10], 10, 64)
	status.Dropped, errs[4] = strconv.ParseUint(fields[11], 10, 64)
	for _, err := range errs {
		if err != nil {
			return PicoEvent{}, false
		}
	}
	return PicoEvent{Kind: "hs", Heater: status}, true
}

// parseBoardConfig reads @cfg,setpoint,rref,mass_g,p_real,hold_s,cal_offset,
// profile_id,profile_name.
func parseBoardConfig(fields []string) (PicoEvent, bool) {
	if len(fields) != 9 {
		return PicoEvent{}, false
	}
	var config BoardConfig
	values := []*float64{&config.Setpoint, &config.Rref, &config.MassG, &config.PReal, &config.HoldS,
		&config.CalOffset}
	for index, value := range values {
		parsed, err := strconv.ParseFloat(fields[1+index], 64)
		if err != nil {
			return PicoEvent{}, false
		}
		*value = parsed
	}
	id, err := strconv.Atoi(fields[7])
	if err != nil {
		return PicoEvent{}, false
	}
	config.ProfileID, config.ProfileName = id, fields[8]
	return PicoEvent{Kind: "cfg", Config: config}, true
}

// parseCycle reads @cycle,start and @cycle,end,<reason>[,<detail>].
func parseCycle(fields []string) (PicoEvent, bool) {
	switch {
	case len(fields) == 2 && fields[1] == "start":
		return PicoEvent{Kind: "cycle", Text: "start"}, true
	case len(fields) == 3 && fields[1] == "end":
		return PicoEvent{Kind: "cycle", Text: "end", Reason: fields[2]}, true
	case len(fields) == 4 && fields[1] == "end":
		return PicoEvent{Kind: "cycle", Text: "end", Reason: fields[2], Detail: fields[3]}, true
	}
	return PicoEvent{}, false
}

// cycleEndText says why a cycle ended, for the message line.
func cycleEndText(reason, detail string) string {
	switch reason {
	case "complete":
		return "hold complete"
	case "abort":
		return "aborted"
	case "stop":
		return "the heater was stopped"
	case "fault":
		return "heater FAULT (see the Heater tab)"
	case "refused":
		switch detail {
		case "uncalibrated":
			return "the board is not calibrated (Calibrate system first)"
		case "hold0":
			return "hold time 0 would hold forever (set a hold time)"
		default:
			return "the heater refused to start (see the Heater tab)"
		}
	}
	return reason
}

// commandSender takes the command lines for the board: the Pico link, or a
// test's recorder.
type commandSender interface {
	Send(command string) bool
}

// pendingCycleTimeout: how long the board has to answer "cycle".
const pendingCycleTimeout = 10 * time.Second

// heaterFirmware reports whether the connected board runs the combined
// heater + optical firmware (version heaterMinimumVersion or later).
func (application *App) heaterFirmware() bool {
	version, err := semver.NewVersion(application.picoVersion)
	return err == nil && !version.LessThan(heaterMinimumVersion)
}

// opticalStop is the command that stops the optical stream: "ostop" on the
// combined firmware, where "stop" stops the heater, else "stop".
func (application *App) opticalStop() string {
	if application.heaterFirmware() {
		return "ostop"
	}
	return "stop"
}

// send queues a command for the board and shows it in the console.
func (application *App) send(command string) {
	application.addConsole(true, command)
	if !application.link.Send(command) {
		application.addConsole(false, "(command not sent: the send queue is full)")
	}
}

// addConsole adds a line to the console and its daily log file.
func (application *App) addConsole(sent bool, text string) {
	line := ConsoleLine{Time: time.Now(), Sent: sent, Text: text}
	application.console.Add(line)
	if application.consoleLog != nil {
		if err := application.consoleLog.Write(line); err != nil && application.message == "" {
			application.message = "Console log: " + err.Error()
		}
	}
}

// heaterIdle reports whether the heater is at rest: IDLE, or WATCH with no
// loss-law fit running. Settings, calibration and cycles start only then.
func (application *App) heaterIdle() bool {
	heater := application.heater
	return application.heaterKnown && (heater.State == "IDLE" || (heater.State == "WATCH" && !heater.Fitting))
}

// cycleSlot is what the Calibrate system / Start Cycle button does now.
type cycleSlot int

const (
	slotHidden     cycleSlot = iota // not the combined firmware, or not connected
	slotCalibrate                   // the board is not calibrated
	slotStartCycle                  // calibrated: a cycle may run
	slotAbortCycle                  // a cycle runs
)

// cycleButton returns the slot's action and whether it can be pressed.
func (application *App) cycleButton() (cycleSlot, bool) {
	if !application.connected || !application.heaterFirmware() {
		return slotHidden, false
	}
	if application.cycleActive || (application.heaterKnown && application.heater.Cycle) {
		return slotAbortCycle, true
	}
	free := application.heaterIdle() && !application.session.Active && application.pendingCycle == ""
	if application.heaterKnown && !application.heater.Calibrated {
		return slotCalibrate, free
	}
	return slotStartCycle, free && application.heaterKnown
}

// pressCycleButton runs the slot's action.
func (application *App) pressCycleButton() {
	slot, enabled := application.cycleButton()
	if !enabled {
		return
	}
	switch slot {
	case slotCalibrate:
		application.askCalibrate()
	case slotStartCycle:
		application.openCycleDialog()
	case slotAbortCycle:
		application.abortCycle()
	}
}

// askCalibrate asks before a calibration (a learning run): it takes over an
// hour and records no optical data.
func (application *App) askCalibrate() {
	config := application.boardConfig
	text := fmt.Sprintf("A learning run heats the block to %.2f °C, holds it for %.0f s and then fits the "+
		"heat-loss law for 60 min while it cools. No optical data is recorded. The block must be at room "+
		"temperature and not drifting.", config.Setpoint, config.HoldS)
	application.openConfirm("Calibrate system", text, "Start calibration", application.calibrate)
}

// calibrate starts the heater's learning run: the plain heater "start" on
// an uncalibrated board.
func (application *App) calibrate() {
	if slot, enabled := application.cycleButton(); slot != slotCalibrate || !enabled {
		return
	}
	application.send("start")
	application.message = "Calibration started: progress in the Heater tab."
}

// openCycleDialog asks for the test name of a cycle.
func (application *App) openCycleDialog() {
	widgets := application.widgets
	widgets.dialogCycle = true
	widgets.dialogOpen, widgets.dialogFocus = true, true
}

// requestCycle sends "cycle"; the recording starts when the board confirms
// with @cycle,start, so a refused cycle leaves no files.
func (application *App) requestCycle(testName string) {
	if slot, enabled := application.cycleButton(); slot != slotStartCycle || !enabled {
		application.message = "A cycle cannot start now."
		return
	}
	application.pendingCycle, application.pendingCycleSince = testName, time.Now()
	application.message = "Starting cycle ..."
	application.send("cycle")
}

// startCycleSession opens the files once the board has started the cycle
// and marks the cycle start at sample 0; if they cannot be opened the cycle
// is aborted.
func (application *App) startCycleSession(testName string) {
	application.pendingCycle = ""
	application.liveView = false
	if err := application.session.Start(application.sessionDirectory(), testName); err != nil {
		application.message = err.Error() + " -- cycle aborted."
		application.send("cycle abort")
		return
	}
	application.session.MarkCycle(true, "")
	application.cycleActive = true
	application.picoState = "cont"
	application.processor = Processor{}
	application.graph.Follow = true
	application.message = "Cycle running: recording until the hold completes."
}

// abortCycle asks the board to end the cycle; the files close when it
// confirms with @cycle,end,abort.
func (application *App) abortCycle() {
	application.send("cycle abort")
	application.message = "Aborting cycle ..."
}

// endCycleSession marks the cycle end and closes the files of a cycle that
// ended.
func (application *App) endCycleSession(why string) {
	application.session.MarkCycle(false, why)
	application.session.Stop()
	application.cycleActive = false
	application.picoState = "idle"
	application.auto = nil
	application.message = "Cycle ended: " + why + "."
}

// handleCycleEvent reacts to @cycle,start and @cycle,end.
func (application *App) handleCycleEvent(event PicoEvent) {
	if event.Text == "start" {
		if application.pendingCycle != "" {
			application.startCycleSession(application.pendingCycle)
		} else if !application.cycleActive {
			application.message = "A cycle started on the board; it is not recorded here."
		}
		return
	}
	why := cycleEndText(event.Reason, event.Detail)
	switch {
	case application.pendingCycle != "":
		application.pendingCycle = ""
		application.message = "Cycle not started: " + why + "."
	case application.cycleActive:
		application.endCycleSession(why)
	default:
		application.message = "A cycle on the board ended: " + why + "."
	}
}

// handleHeaterStatus takes an @hs line. A cycle running on the board with
// no recording here (started before a reconnect) is pointed out.
func (application *App) handleHeaterStatus(status HeaterStatus) {
	application.heater, application.heaterKnown = status, true
	if status.Cycle && !application.cycleActive && application.pendingCycle == "" {
		application.message = "A cycle is running on the board without a recording here; Abort cycle ends it."
	}
}

// checkPendingCycle gives up on a "cycle" the board never answered.
func (application *App) checkPendingCycle(now time.Time) {
	if application.pendingCycle != "" && now.Sub(application.pendingCycleSince) > pendingCycleTimeout {
		application.pendingCycle = ""
		application.message = "The board did not answer 'cycle'."
	}
}

// cycleRefusal handles an @err that answers a pending "cycle"; true if it did.
func (application *App) cycleRefusal(text string) bool {
	if application.pendingCycle == "" {
		return false
	}
	switch text {
	case "@err,busy,cycle":
		application.message = "Cycle not started: a cycle is already running."
	case "@err,busy,cont":
		application.message = "Cycle not started: the optical stream is running (stop it first)."
	default:
		return false
	}
	application.pendingCycle = ""
	return true
}
