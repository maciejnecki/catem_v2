package main

import (
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
)

// ledCycle alternates the J12 LEDs from the GUI: blue on for LEDBlueSeconds,
// then red on for LEDRedSeconds, repeating with no dark gap (the board
// switches one off when the other comes on). The window goroutine times it,
// so a swap can be late by a frame plus the link's latency (tens of ms). It
// never starts on its own and ends when the board disconnects; the raw
// file's led column records what the board reported, not what was sent.
type ledCycle struct {
	active   bool
	blueOn   bool
	nextSwap time.Time
}

// toggleLEDCycle starts the cycle, blue first, or stops it.
func (application *App) toggleLEDCycle() {
	if application.ledCycle.active {
		application.stopLEDCycle()
		return
	}
	if !application.connected {
		return
	}
	application.ledCycle = ledCycle{active: true}
	application.swapLED(time.Now())
}

// stopLEDCycle ends the cycle and switches both LEDs off.
func (application *App) stopLEDCycle() {
	if !application.ledCycle.active {
		return
	}
	application.ledCycle.active = false
	application.send("blue off")
	application.send("red off")
}

// stepLEDCycle swaps the LEDs once the current one's on-time is up. On
// disconnection the cycle ends without commands, since none can be sent.
func (application *App) stepLEDCycle(now time.Time) {
	cycle := &application.ledCycle
	if !cycle.active {
		return
	}
	if !application.connected {
		cycle.active = false
		return
	}
	if now.Before(cycle.nextSwap) {
		return
	}
	application.swapLED(now)
}

// swapLED switches on the LED whose turn it is and sets the next swap one
// on-time after this one was due, so late swaps do not add up; after a stall
// longer than the on-time it counts from now. The swaps bypass the console
// so short on-times do not flood it and its daily log; only a command the
// send queue refused is noted there.
func (application *App) swapLED(now time.Time) {
	cycle := &application.ledCycle
	cycle.blueOn = !cycle.blueOn
	command, seconds := "red on", application.settings.LEDRedSeconds
	if cycle.blueOn {
		command, seconds = "blue on", application.settings.LEDBlueSeconds
	}
	if !application.link.Send(command) {
		application.addConsole(false, "(LED cycle: "+command+" not sent: the send queue is full)")
	}
	onTime := time.Duration(seconds * float64(time.Second))
	due := cycle.nextSwap
	if due.IsZero() || now.Sub(due) > onTime {
		due = now
	}
	cycle.nextSwap = due.Add(onTime)
	if application.window != nil {
		time.AfterFunc(cycle.nextSwap.Sub(now), application.window.Invalidate)
	}
}

// layoutLEDCycle: the Start / Stop LED cycle button and the blue and red
// on-time steppers, under the output buttons on the Acquisition card.
func (application *App) layoutLEDCycle(gtx C) D {
	widgets := &application.widgets.control
	settings := &application.settings
	for widgets.ledCycle.Clicked(gtx) {
		application.toggleLEDCycle()
	}

	// Each on-time stepper; a new value applies from the next swap
	onTimeRow := func(control *stepper, label string, value *float64) layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			direction, dimensions := application.stepperRow(gtx, control, label, formatSpan(*value))
			if direction != 0 {
				*value = stepLadder(ladderLEDSeconds, *value, direction)
				application.settingsChanged()
			}
			return dimensions
		})
	}
	return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				caption, background := "Start LED cycle (blue, red)", colourMuted
				if application.ledCycle.active {
					caption, background = "Stop LED cycle", colourWarning
				}
				if !application.connected {
					gtx = gtx.Disabled()
				}
				style := application.smallButtonStyle(&widgets.ledCycle, caption)
				style.Background = background
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return style.Layout(gtx)
			}),
			onTimeRow(&widgets.ledBlue, "Blue on for", &settings.LEDBlueSeconds),
			onTimeRow(&widgets.ledRed, "Red on for", &settings.LEDRedSeconds),
		)
	})
}
