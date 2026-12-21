package main

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
)

// BoardOutputs is the board's @out line: the pump, the STAT LED and the red
// and blue LEDs (J12, 0-100 %). The board never has red and blue on together.
type BoardOutputs struct {
	Pump, Stat bool
	Red, Blue  int // %
}

// BoardProfile is one entry of @profiles.
type BoardProfile struct {
	ID   int
	Name string
}

// parseOutputs reads @out,pump,stat,red,blue.
func parseOutputs(fields []string) (PicoEvent, bool) {
	if len(fields) != 5 {
		return PicoEvent{}, false
	}
	var numbers [4]int
	for index := range numbers {
		value, err := strconv.Atoi(fields[1+index])
		if err != nil || value < 0 || value > 100 {
			return PicoEvent{}, false
		}
		numbers[index] = value
	}
	if numbers[0] > 1 || numbers[1] > 1 {
		return PicoEvent{}, false
	}
	return PicoEvent{Kind: "outputs", Outputs: BoardOutputs{Pump: numbers[0] == 1, Stat: numbers[1] == 1,
		Red: numbers[2], Blue: numbers[3]}}, true
}

// parseProfiles reads @profiles,id,name,id,name,...
func parseProfiles(fields []string) (PicoEvent, bool) {
	if len(fields) < 3 || len(fields)%2 != 1 {
		return PicoEvent{}, false
	}
	var profiles []BoardProfile
	for index := 1; index < len(fields); index += 2 {
		id, err := strconv.Atoi(fields[index])
		if err != nil {
			return PicoEvent{}, false
		}
		profiles = append(profiles, BoardProfile{ID: id, Name: fields[index+1]})
	}
	return PicoEvent{Kind: "profiles", Profiles: profiles}, true
}

// boardOutput is one switchable output of the control panel: its command
// and how to read its state from @out.
type boardOutput struct {
	command, label string
	on             func(BoardOutputs) bool
	colour         color.NRGBA
}

var boardOutputList = []boardOutput{
	{command: "pump", label: "Pump", on: func(outputs BoardOutputs) bool { return outputs.Pump },
		colour: color.NRGBA{R: 30, G: 130, B: 90, A: 255}},
	{command: "red", label: "Red LED", on: func(outputs BoardOutputs) bool { return outputs.Red > 0 },
		colour: colourLEDRed},
	{command: "blue", label: "Blue LED", on: func(outputs BoardOutputs) bool { return outputs.Blue > 0 },
		colour: colourLEDBlue},
}

// toggleOutput switches one output: "pump on" / "pump off" from the state the
// board last reported, the plain toggle while that is not known yet. The
// board answers with @out, which updates the button. While the LED cycle
// runs, Red or Blue stops it (both LEDs off) and switches nothing else.
func (application *App) toggleOutput(index int) {
	if !application.connected {
		return
	}
	output := boardOutputList[index]
	command := output.command

	// Red or blue pressed while the LED cycle runs only stops the cycle
	if application.ledCycle.active && (command == "red" || command == "blue") {
		application.stopLEDCycle()
		return
	}
	if application.outputsKnown {
		if output.on(application.outputs) {
			command += " off"
		} else {
			command += " on"
		}
	}
	application.send(command)
}

// ledState is the raw file's led cell: the LED the board last reported on
// ("blue", "red" or "off"), empty while no @out has come since connecting.
func (application *App) ledState() string {
	switch {
	case !application.outputsKnown:
		return ""
	case application.outputs.Blue > 0:
		return "blue"
	case application.outputs.Red > 0:
		return "red"
	}
	return "off"
}

// controlCommand is a plain button of the control panel.
type controlCommand struct {
	caption, command string
	enabled          func(*App) bool
}

func always(*App) bool { return true }

// controlCommands are the control panel's plain buttons, in order.
var controlCommands = []controlCommand{
	{caption: "Stop heater", command: "stop", enabled: func(application *App) bool {
		return application.heaterKnown && application.heater.State != "IDLE" && application.heater.State != "FAULT"
	}},
	{caption: "Clear fault", command: "clearfault", enabled: func(application *App) bool {
		return application.heaterKnown && application.heater.State == "FAULT"
	}},
	{caption: "Status", command: "status", enabled: always},
	{caption: "Read sensors", command: "monitor", enabled: always},
	{caption: "Drift", command: "drift", enabled: always},
	{caption: "Profiles", command: "profile", enabled: always},
}

// pressControl runs a plain control button.
func (application *App) pressControl(index int) {
	control := controlCommands[index]
	if !application.connected || !control.enabled(application) {
		return
	}
	application.send(control.command)
}

// refreshBoard asks the board for everything the GUI shows.
func (application *App) refreshBoard() {
	for _, command := range []string{"hs", "cfg", "outs", "profs"} {
		application.send(command)
	}
}

// calibrateZero asks, then sends "cal 0.0": the block sits at 0 °C (ice
// bath) and the board moves cal_offset so its reading becomes 0.000 °C. The
// board keeps the new offset only in RAM, so "save" follows, then "cfg".
func (application *App) calibrateZero() {
	if !application.connected || !application.heaterIdle() || application.cycleActive {
		return
	}
	application.openConfirm("Zero the block sensor",
		"Is the block at exactly 0 °C (ice bath)? The board shifts its sensor offset so the current "+
			"reading becomes 0.000 °C and saves the settings.",
		"Calibrate", func() {
			for _, command := range []string{"cal 0.0", "save", "cfg"} {
				application.send(command)
			}
		})
}

// recalibrateFree: a new learning run can start only while the heater is
// idle (no loss-law fit running), with no acquisition or cycle.
func (application *App) recalibrateFree() bool {
	return application.connected && application.heaterIdle() && !application.cycleActive &&
		!application.session.Active && application.pendingCycle == ""
}

// recalibrate asks, then discards the active profile's learned model and
// starts a learning run: "reset" clears k, R_ba, post_rise and the loss law,
// "save" stores the cleared profile, "start" on the now uncalibrated board
// runs the learning run, which saves its results itself when it ends.
func (application *App) recalibrate() {
	if !application.recalibrateFree() {
		return
	}
	config := application.boardConfig
	application.openConfirm("Calibrate profile",
		fmt.Sprintf("Discard the learned values of profile #%d %s and start a learning run? The block is "+
			"heated to %.2f °C, held for %.0f s, then the heat-loss law is fitted for 60 min while it cools. "+
			"The block must be at room temperature and not drifting. The old values are lost.",
			config.ProfileID, config.ProfileName, config.Setpoint, config.HoldS),
		"Reset and calibrate", func() {
			if !application.recalibrateFree() {
				return
			}
			for _, command := range []string{"reset", "save", "start"} {
				application.send(command)
			}
			application.message = "Calibration started: learned values reset."
		})
}

// selectProfile asks before switching the board to another block profile:
// the board loads that profile's settings and model.
func (application *App) selectProfile(profile BoardProfile) {
	if !application.heaterIdle() || application.cycleActive {
		application.message = "The profile can be changed only while the heater is idle."
		return
	}
	if application.boardConfig.ProfileID == profile.ID {
		return
	}
	application.openConfirm("Switch block profile",
		fmt.Sprintf("Switch to profile #%d %s? The board loads that block's settings and calibration; "+
			"settings not applied in this tab are discarded.", profile.ID, profile.Name),
		"Switch", func() {
			application.send("profile " + strconv.Itoa(profile.ID))
			application.message = fmt.Sprintf("Profile #%d %s selected.", profile.ID, profile.Name)
		})
}

// controlWidgets are the control panel's buttons.
type controlWidgets struct {
	outputs  [3]widget.Clickable
	commands [6]widget.Clickable
	calZero  widget.Clickable
	recal    widget.Clickable
	profiles []widget.Clickable
	ledCycle widget.Clickable
	ledBlue  stepper
	ledRed   stepper
}

// layoutOutputButtons: the pump and the red and blue LEDs as on/off
// buttons of equal width, in one row (on the Acquisition tab).
func (application *App) layoutOutputButtons(gtx C) D {
	widgets := &application.widgets.control
	for index := range widgets.outputs {
		for widgets.outputs[index].Clicked(gtx) {
			application.toggleOutput(index)
		}
	}
	var outputs []layout.FlexChild
	for index, output := range boardOutputList {
		if index > 0 {
			outputs = append(outputs, layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout))
		}
		outputs = append(outputs, layout.Flexed(1, func(gtx C) D {
			caption, background := output.label+": ?", colourMuted
			if application.outputsKnown {
				if output.on(application.outputs) {
					caption, background = output.label+": ON", output.colour
				} else {
					caption = output.label + ": off"
				}
			}
			if !application.connected {
				gtx = gtx.Disabled()
			}
			style := application.smallButtonStyle(&widgets.outputs[index], caption)
			style.Background = background
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return style.Layout(gtx)
		}))
	}
	return layout.Flex{}.Layout(gtx, outputs...)
}

// layoutControlPanel: the heater and read-out commands, in rows.
func (application *App) layoutControlPanel(gtx C) D {
	widgets := &application.widgets.control
	for index := range widgets.commands {
		for widgets.commands[index].Clicked(gtx) {
			application.pressControl(index)
		}
	}
	for widgets.calZero.Clicked(gtx) {
		application.calibrateZero()
	}
	for widgets.recal.Clicked(gtx) {
		application.recalibrate()
	}

	commandRow := func(from, to int, extra ...layout.FlexChild) layout.Widget {
		return func(gtx C) D {
			var buttons []layout.FlexChild
			for index := from; index < to; index++ {
				buttons = append(buttons, layout.Rigid(func(gtx C) D {
					if !application.connected || !controlCommands[index].enabled(application) {
						gtx = gtx.Disabled()
					}
					return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
						return application.smallButton(gtx, &widgets.commands[index], controlCommands[index].caption)
					})
				}))
			}
			return layout.Flex{}.Layout(gtx, append(buttons, extra...)...)
		}
	}
	calZero := layout.Rigid(func(gtx C) D {
		if !application.connected || !application.heaterIdle() || application.cycleActive {
			gtx = gtx.Disabled()
		}
		return application.smallButton(gtx, &widgets.calZero, "Cal 0.0 °C")
	})
	recal := layout.Rigid(func(gtx C) D {
		if !application.recalibrateFree() {
			gtx = gtx.Disabled()
		}
		return layout.Inset{Left: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
			return application.smallButton(gtx, &widgets.recal, "Calibrate")
		})
	})
	row := func(widget layout.Widget) layout.FlexChild {
		return layout.Rigid(func(gtx C) D { return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, widget) })
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		row(commandRow(0, 2, calZero, recal)),
		row(commandRow(2, len(controlCommands))),
	)
}

// layoutProfiles: one button per block profile, the active one highlighted.
func (application *App) layoutProfiles(gtx C) D {
	widgets := &application.widgets.control
	if len(widgets.profiles) != len(application.profiles) {
		widgets.profiles = make([]widget.Clickable, len(application.profiles))
	}
	for index := range widgets.profiles {
		for widgets.profiles[index].Clicked(gtx) {
			application.selectProfile(application.profiles[index])
		}
	}
	if len(application.profiles) == 0 {
		return application.text(fmt.Sprintf("Profile #%d %s", application.boardConfig.ProfileID,
			application.boardConfig.ProfileName), colourMuted)(gtx)
	}
	free := application.heaterIdle() && !application.cycleActive
	var buttons []layout.FlexChild
	for index, profile := range application.profiles {
		buttons = append(buttons, layout.Rigid(func(gtx C) D {
			active := profile.ID == application.boardConfig.ProfileID
			if !free && !active {
				gtx = gtx.Disabled()
			}
			caption := strings.TrimSpace(profile.Name)
			if caption == "" {
				caption = "#" + strconv.Itoa(profile.ID)
			}
			style := application.smallButtonStyle(&widgets.profiles[index], caption)
			if active {
				style.Background = colourProcessed
			} else {
				style.Background = colourMuted
			}
			return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, style.Layout)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(application.text("Block profile", colourMuted)),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{}.Layout(gtx, buttons...)
			})
		}),
	)
}
