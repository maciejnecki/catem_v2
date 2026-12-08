package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// panelWidthDp is the right column's width on every tab: wide enough for the
// Heater tab's console, whose lines are about 80 characters.
const panelWidthDp = 560

// heaterControls holds the widgets of the Heater and Settings tabs and of
// the confirmation dialog.
type heaterControls struct {
	heaterTab, boardTab widget.Clickable
	control             controlWidgets
	consoleList         widget.List
	cycleSlot           widget.Clickable
	clearConsole        widget.Clickable
	board               BoardForm

	confirmOpen, confirmFocus bool
	confirmTitle, confirmText string
	confirmCaption            string
	confirmAction             func()
	confirmOK, confirmCancel  widget.Clickable
	confirmScrim              int
}

// initHeaterControls sets up the heater widgets.
func (widgets *heaterControls) initHeaterControls() {
	widgets.consoleList.Axis = layout.Vertical
	widgets.consoleList.ScrollToEnd = true
	for index := range widgets.board.editors {
		widgets.board.editors[index].SingleLine = true
	}
}

// heaterTabsShown: the Heater and Settings tabs exist for the combined
// firmware only.
func (application *App) heaterTabsShown() bool {
	return application.connected && application.heaterFirmware()
}

// panelWidth is the right column's width in dp, the same on every tab.
func (application *App) panelWidth() int {
	return panelWidthDp
}

// editingHeaterText reports whether a heater text field has the focus.
func (application *App) editingHeaterText(gtx C) bool {
	widgets := application.widgets
	for index := range widgets.board.editors {
		if gtx.Focused(&widgets.board.editors[index]) {
			return true
		}
	}
	return false
}

// cycleSlotButton draws the Calibrate system / Start Cycle / Abort cycle
// button; nothing for a board without the heater.
func (application *App) cycleSlotButton(gtx C, button *widget.Clickable) D {
	for button.Clicked(gtx) {
		application.pressCycleButton()
	}
	slot, enabled := application.cycleButton()
	var caption string
	background := colourProcessed
	switch slot {
	case slotHidden:
		return D{}
	case slotCalibrate:
		caption = "Calibrate system"
		background = color.NRGBA{R: 120, G: 80, B: 170, A: 255}
	case slotStartCycle:
		caption = "Start Cycle"
	case slotAbortCycle:
		caption = "Abort cycle"
		background = colourWarning
	}
	if !enabled {
		gtx = gtx.Disabled()
	}
	style := material.Button(application.theme, button, caption)
	style.Background = background
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, style.Layout)
}

// heaterSummary is the Heater tab's status text from the last @hs.
func (application *App) heaterSummary() (string, color.NRGBA) {
	if !application.heaterKnown {
		return "No heater status yet.", colourMuted
	}
	heater := application.heater
	parts := []string{"State " + heater.State}
	if math.IsNaN(heater.Temp) || !heater.SensorOK {
		parts = append(parts, "T no reading")
	} else {
		parts = append(parts, fmt.Sprintf("T %.3f °C", heater.Temp))
	}
	parts = append(parts, fmt.Sprintf("setpoint %.2f °C", heater.Setpoint))
	if heater.State == "HOLD" {
		parts = append(parts, fmt.Sprintf("hold %d / %d s", heater.HoldElapsed, heater.HoldS))
	}
	if heater.Run != "-" && heater.Run != "" {
		parts = append(parts, "run "+heater.Run)
	}
	switch {
	case heater.Fitting:
		parts = append(parts, "calibrating: fitting the loss law (60 min)")
	case heater.Calibrated:
		parts = append(parts, "calibrated")
	case heater.Run == "learn":
		parts = append(parts, "calibrating: learning run")
	default:
		parts = append(parts, "not calibrated")
	}
	if heater.Cycle {
		parts = append(parts, "cycle running")
	}
	if heater.Dropped > 0 {
		parts = append(parts, fmt.Sprintf("%d text lines lost on the board", heater.Dropped))
	}
	colour := color.NRGBA{A: 255}
	if heater.State == "FAULT" {
		parts = append(parts, "FAULT: "+heater.Fault)
		colour = colourWarning
	}
	return strings.Join(parts, " · "), colour
}

// layoutHeaterTab: the heater status, the control panel, then the read-only
// console filling the rest. The cycle button is on the Acquisition tab only.
func (application *App) layoutHeaterTab(gtx C) D {
	summary, summaryColour := application.heaterSummary()
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return application.card(gtx, "Heater", func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return application.text(summary, summaryColour)(gtx)
			})
		}),
		layout.Rigid(func(gtx C) D {
			return application.card(gtx, "Control panel", func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return application.layoutControlPanel(gtx)
			})
		}),
		layout.Flexed(1, application.layoutConsole),
	)
}

// consoleColour: commands sent in blue, errors and faults in red.
func consoleColour(line ConsoleLine) color.NRGBA {
	switch {
	case line.Sent:
		return colourProcessed
	case strings.HasPrefix(line.Text, "@err"), strings.HasPrefix(line.Text, "[FAULT]"),
		strings.HasPrefix(line.Text, "[RTD] fault"):
		return colourWarning
	}
	return color.NRGBA{R: 30, G: 34, B: 40, A: 255}
}

// layoutConsole: every line that is not part of the sample stream, newest
// at the bottom; it follows new lines unless scrolled up. Read only: the
// board is controlled with the buttons above.
func (application *App) layoutConsole(gtx C) D {
	widgets := application.widgets
	for widgets.clearConsole.Clicked(gtx) {
		application.console.Lines = nil
	}
	lines := application.console.Lines
	return application.card(gtx, "", func(gtx C) D {
		gtx.Constraints.Min = gtx.Constraints.Max
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
					if len(lines) == 0 {
						gtx = gtx.Disabled()
					}
					return application.smallButton(gtx, &widgets.clearConsole, "Clear terminal")
				})
			}),
			layout.Flexed(1, func(gtx C) D { return application.layoutConsoleLines(gtx, lines) }),
		)
	})
}

// layoutConsoleLines draws the console's lines in its scrolling list.
func (application *App) layoutConsoleLines(gtx C, lines []ConsoleLine) D {
	gtx.Constraints.Min = gtx.Constraints.Max
	return material.List(application.theme, &application.widgets.consoleList).Layout(gtx, len(lines),
		func(gtx C, index int) D {
			line := lines[index]
			direction := "<"
			if line.Sent {
				direction = ">"
			}
			label := material.Label(application.theme, unit.Sp(12),
				line.Time.Format("15:04:05")+" "+direction+" "+line.Text)
			label.Font.Typeface = monospaceTypeface
			label.Color = consoleColour(line)
			return label.Layout(gtx)
		})
}

// layoutBoardSettings: the Settings tab, the heater's settings as the board
// reports them, with Apply (set ... and save) and Revert.
func (application *App) layoutBoardSettings(gtx C) D {
	widgets := application.widgets
	form := &widgets.board
	for form.apply.Clicked(gtx) {
		application.applyBoardSettings()
	}
	for form.revert.Clicked(gtx) {
		form.Revert()
	}
	return application.card(gtx, "Heater settings", func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		if !form.known {
			return application.text("Waiting for the settings from the board ...", colourMuted)(gtx)
		}
		var children []layout.FlexChild
		for index, field := range boardFields {
			children = append(children, layout.Rigid(func(gtx C) D {
				return application.layoutBoardField(gtx, index, field)
			}))
		}
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, application.layoutProfiles)
		}))
		if application.heaterKnown && !application.heater.Calibrated && form.shown.HoldS < 1200 {
			children = append(children, layout.Rigid(application.text(
				"A calibration run needs a hold time of 1200 s or more (1800 recommended).", colourWarning)))
		}
		if !application.heaterIdle() {
			children = append(children, layout.Rigid(application.text(
				"Settings can be applied only while the heater is idle.", colourMuted)))
		}
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						if !application.heaterIdle() || application.cycleActive {
							gtx = gtx.Disabled()
						}
						return application.smallButton(gtx, &form.apply, "Apply and save")
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
					layout.Rigid(func(gtx C) D { return application.smallButton(gtx, &form.revert, "Revert") }),
				)
			})
		}))
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// layoutBoardField: label, editor and unit of one setting; the label turns
// blue while the field differs from the board.
func (application *App) layoutBoardField(gtx C, index int, field boardField) D {
	form := &application.widgets.board
	labelColour := colourMuted
	if form.Changed(index) {
		labelColour = colourProcessed
	}
	return layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(3)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, application.text(field.label, labelColour)),
			layout.Rigid(func(gtx C) D {
				gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(120), gtx.Dp(120)
				return application.borderedEditor(gtx, &form.editors[index], "")
			}),
			layout.Rigid(func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Dp(30)
				return layout.Inset{Left: unit.Dp(6)}.Layout(gtx, application.text(field.unit, colourMuted))
			}),
		)
	})
}

// openConfirm shows a question with an OK button that runs action.
func (application *App) openConfirm(title, text, caption string, action func()) {
	widgets := application.widgets
	widgets.confirmOpen, widgets.confirmFocus = true, true
	widgets.confirmTitle, widgets.confirmText, widgets.confirmCaption = title, text, caption
	widgets.confirmAction = action
}

// confirm runs the confirmation dialog's action and closes it.
func (application *App) confirm() {
	widgets := application.widgets
	if !widgets.confirmOpen {
		return
	}
	widgets.confirmOpen = false
	if widgets.confirmAction != nil {
		widgets.confirmAction()
	}
}

// layoutConfirmDialog draws the confirmation dialog over the dimmed window
// while it is open; Enter confirms, Escape cancels.
func (application *App) layoutConfirmDialog(gtx C) {
	widgets := application.widgets
	if widgets.confirmOK.Clicked(gtx) {
		application.confirm()
	}
	if widgets.confirmCancel.Clicked(gtx) {
		widgets.confirmOpen = false
	}
	if !widgets.confirmOpen {
		return
	}
	area := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
	event.Op(gtx.Ops, &widgets.confirmScrim)
	for {
		_, ok := gtx.Event(pointer.Filter{
			Target:  &widgets.confirmScrim,
			Kinds:   pointer.Press | pointer.Drag | pointer.Release | pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
			ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
		})
		if !ok {
			break
		}
	}
	paint.FillShape(gtx.Ops, colourScrim, clip.Rect{Max: gtx.Constraints.Max}.Op())
	area.Pop()
	if widgets.confirmFocus {
		widgets.confirmFocus = false
		gtx.Execute(key.FocusCmd{})
	}

	gtx.Constraints.Min = gtx.Constraints.Max
	layout.Center.Layout(gtx, func(gtx C) D {
		width := gtx.Dp(520)
		gtx.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, gtx.Constraints.Max.Y)}
		return application.card(gtx, widgets.confirmTitle, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(application.text(widgets.confirmText, color.NRGBA{A: 255})),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: unit.Dp(12)}.Layout(gtx, func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 0)} }),
							layout.Rigid(func(gtx C) D {
								return material.Button(application.theme, &widgets.confirmCancel, "Cancel (Esc)").Layout(gtx)
							}),
							layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
							layout.Rigid(func(gtx C) D {
								return material.Button(application.theme, &widgets.confirmOK,
									widgets.confirmCaption+" (Enter)").Layout(gtx)
							}),
						)
					})
				}),
			)
		})
	})
}
