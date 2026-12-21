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
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"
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
	copyConsole         widget.Clickable
	copySelected        widget.Clickable
	copyIcon            *widget.Icon
	consoleSelect       consoleSelection
	consoleRows         []consoleRow
	consoleTag          int
	consoleDragging     bool
	board               BoardForm

	confirmOpen, confirmFocus bool
	confirmTitle, confirmText string
	confirmCaption            string
	confirmAction             func()
	confirmOK, confirmCancel  widget.Clickable
	confirmScrim              int

	confirmAltCaption string
	confirmAltAction  func()
	confirmAlt        widget.Clickable
}

// initHeaterControls sets up the heater widgets.
func (widgets *heaterControls) initHeaterControls() {
	widgets.consoleList.Axis = layout.Vertical
	widgets.consoleList.ScrollToEnd = true
	widgets.copyIcon, _ = widget.NewIcon(icons.ContentContentCopy)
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
// at the bottom; it follows new lines unless scrolled up or lines are
// selected. Read only: the board is controlled with the buttons above. Lines
// are selected with the mouse (press and drag, Shift+click to extend, Ctrl+A
// for all) and copied with Ctrl+C or Copy selected; the icon copies all.
func (application *App) layoutConsole(gtx C) D {
	widgets := application.widgets
	console := &application.console
	for widgets.clearConsole.Clicked(gtx) {
		console.Clear()
		widgets.consoleSelect = consoleSelection{}
	}
	for widgets.copyConsole.Clicked(gtx) {
		application.copyConsoleLines(gtx, 0, len(console.Lines)-1)
	}
	for widgets.copySelected.Clicked(gtx) {
		application.copyConsoleSelection(gtx)
	}
	selected := widgets.consoleSelect.Count(console)
	widgets.consoleList.ScrollToEnd = selected == 0
	return application.card(gtx, "", func(gtx C) D {
		gtx.Constraints.Min = gtx.Constraints.Max
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							if len(console.Lines) == 0 {
								gtx = gtx.Disabled()
							}
							return application.smallButton(gtx, &widgets.clearConsole, "Clear terminal")
						}),
						layout.Rigid(func(gtx C) D {
							if selected == 0 {
								return D{}
							}
							return layout.Inset{Left: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
								return application.smallButton(gtx, &widgets.copySelected,
									fmt.Sprintf("Copy selected (%d)", selected))
							})
						}),
						layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 0)} }),
						layout.Rigid(func(gtx C) D {
							if len(console.Lines) == 0 {
								gtx = gtx.Disabled()
							}
							if widgets.copyIcon == nil {
								return application.smallButton(gtx, &widgets.copyConsole, "Copy all")
							}
							button := material.IconButton(application.theme, &widgets.copyConsole, widgets.copyIcon,
								"Copy the whole terminal")
							button.Size = unit.Dp(18)
							button.Inset = layout.UniformInset(unit.Dp(5))
							button.Background = color.NRGBA{R: 228, G: 232, B: 238, A: 255}
							button.Color = color.NRGBA{R: 60, G: 66, B: 76, A: 255}
							return button.Layout(gtx)
						}),
					)
				})
			}),
			layout.Flexed(1, application.layoutConsoleLines),
		)
	})
}

// colourSelected is the background of selected terminal lines.
var colourSelected = color.NRGBA{R: 200, G: 220, B: 250, A: 255}

// layoutConsoleLines draws the console's lines in its scrolling list, the
// selected ones on a light blue background, and remembers where each
// visible line went for the next frame's mouse input.
func (application *App) layoutConsoleLines(gtx C) D {
	widgets := application.widgets
	console := &application.console
	gtx.Constraints.Min = gtx.Constraints.Max
	size := gtx.Constraints.Max
	application.consoleInput(gtx, size.X)

	area := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, &widgets.consoleTag)
	heights := make(map[int]int)
	dims := material.List(application.theme, &widgets.consoleList).Layout(gtx, len(console.Lines),
		func(gtx C, index int) D {
			line := console.Lines[index]
			label := material.Label(application.theme, unit.Sp(12), line.Display())
			label.Font.Typeface = monospaceTypeface
			label.Color = consoleColour(line)
			macro := op.Record(gtx.Ops)
			dims := label.Layout(gtx)
			call := macro.Stop()
			if widgets.consoleSelect.Contains(console, index) {
				paint.FillShape(gtx.Ops, colourSelected,
					clip.Rect{Max: image.Pt(gtx.Constraints.Max.X, dims.Size.Y)}.Op())
			}
			call.Add(gtx.Ops)
			heights[index] = dims.Size.Y
			return dims
		})
	area.Pop()
	widgets.consoleRows = consoleRows(widgets.consoleList.Position.First, widgets.consoleList.Position.Offset, heights)
	return dims
}

// consoleInput handles the mouse and the keys of the terminal: selecting
// lines, Ctrl+C, Ctrl+A and Escape. width is the list's width, for keeping
// presses on its scrollbar out of the selection.
func (application *App) consoleInput(gtx C, width int) {
	widgets := application.widgets
	console := &application.console
	tag := &widgets.consoleTag
	for {
		received, ok := gtx.Event(
			pointer.Filter{Target: tag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel},
			key.Filter{Focus: tag, Name: "C", Required: key.ModShortcut},
			key.Filter{Focus: tag, Name: "A", Required: key.ModShortcut},
			key.Filter{Focus: tag, Name: key.NameEscape},
		)
		if !ok {
			return
		}
		switch received := received.(type) {
		case pointer.Event:
			application.consolePointer(gtx, received, width)
		case key.Event:
			if received.State != key.Press {
				continue
			}
			switch received.Name {
			case "C":
				application.copyConsoleSelection(gtx)
			case "A":
				if len(console.Lines) > 0 {
					widgets.consoleSelect = consoleSelection{anchor: console.Dropped,
						end: console.Dropped + len(console.Lines) - 1, active: true}
				}
			case key.NameEscape:
				widgets.consoleSelect = consoleSelection{}
			}
		}
	}
}

// consolePointer: a press on a line selects it (Shift+press extends the
// selection to it), dragging moves the selection's end, a press below the
// last line clears it.
func (application *App) consolePointer(gtx C, received pointer.Event, width int) {
	widgets := application.widgets
	console := &application.console
	switch received.Kind {
	case pointer.Press:
		widgets.consoleDragging = false
		if received.Buttons != pointer.ButtonPrimary || received.Position.X >= float32(width-gtx.Dp(12)) {
			return
		}
		gtx.Execute(key.FocusCmd{Tag: &widgets.consoleTag})
		index, below, ok := rowAt(widgets.consoleRows, int(received.Position.Y))
		if !ok || below {
			widgets.consoleSelect = consoleSelection{}
			return
		}
		number := console.Dropped + index
		if received.Modifiers.Contain(key.ModShift) && widgets.consoleSelect.active {
			widgets.consoleSelect.end = number
		} else {
			widgets.consoleSelect = consoleSelection{anchor: number, end: number, active: true}
		}
		widgets.consoleDragging = true
	case pointer.Drag:
		if !widgets.consoleDragging {
			return
		}
		if index, _, ok := rowAt(widgets.consoleRows, int(received.Position.Y)); ok {
			widgets.consoleSelect.end = console.Dropped + index
		}
	case pointer.Release, pointer.Cancel:
		widgets.consoleDragging = false
	}
}

// copyConsoleLines copies lines from..to of the terminal to the clipboard.
func (application *App) copyConsoleLines(gtx C, from, to int) {
	text := application.console.Text(from, to)
	if text == "" {
		return
	}
	copyToClipboard(gtx, text)
	application.message = fmt.Sprintf("Copied %d terminal lines.", strings.Count(text, "\n"))
}

// copyConsoleSelection copies the selected terminal lines.
func (application *App) copyConsoleSelection(gtx C) {
	if from, to, ok := application.widgets.consoleSelect.Range(&application.console); ok {
		application.copyConsoleLines(gtx, from, to)
	}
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
	application.openChoice(title, text, caption, action, "", nil)
}

// openChoice shows a question with an OK button that runs action (also on
// Enter) and, with an altCaption, a second button that runs altAction.
func (application *App) openChoice(title, text, caption string, action func(), altCaption string,
	altAction func()) {
	widgets := application.widgets
	widgets.confirmOpen, widgets.confirmFocus = true, true
	widgets.confirmTitle, widgets.confirmText, widgets.confirmCaption = title, text, caption
	widgets.confirmAction = action
	widgets.confirmAltCaption, widgets.confirmAltAction = altCaption, altAction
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
// while it is open; Enter confirms, Escape cancels. A second action, if
// set, has its own button.
func (application *App) layoutConfirmDialog(gtx C) {
	widgets := application.widgets
	if widgets.confirmOK.Clicked(gtx) {
		application.confirm()
	}
	if widgets.confirmAlt.Clicked(gtx) && widgets.confirmOpen {
		widgets.confirmOpen = false
		if widgets.confirmAltAction != nil {
			widgets.confirmAltAction()
		}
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
								if widgets.confirmAltCaption == "" {
									return D{}
								}
								return layout.Inset{Right: unit.Dp(10)}.Layout(gtx,
									material.Button(application.theme, &widgets.confirmAlt, widgets.confirmAltCaption).Layout)
							}),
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
