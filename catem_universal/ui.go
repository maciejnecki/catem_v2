package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"runtime"
	"slices"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// Window colours outside the graph.
var (
	colourWindow  = color.NRGBA{R: 243, G: 244, B: 247, A: 255}
	colourCard    = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	colourMuted   = color.NRGBA{R: 105, G: 112, B: 125, A: 255}
	colourWarning = color.NRGBA{R: 190, G: 40, B: 40, A: 255}
	colourGood    = color.NRGBA{R: 30, G: 130, B: 70, A: 255}
)

type (
	C = layout.Context
	D = layout.Dimensions
)

// stepper is a "- value +" control.
type stepper struct {
	minus, plus widget.Clickable
}

// stageRow holds the controls of one filter stage.
type stageRow struct {
	enabled          widget.Bool
	up, down, remove widget.Clickable
	first, second    stepper
}

// stageKindsInOrder is the order of the "add stage" buttons.
var stageKindsInOrder = []StageKind{StageMean, StageMedian, StageExponential, StageBlock, StageButterworth,
	StageSavGol}

// controls holds every widget of the window.
type controls struct {
	startStop, live, timedStart, timedCancel    widget.Clickable
	liveView, openTrace, checkADC               widget.Clickable
	stabilityK                                  stepper
	diagnosticsToggle                           widget.Clickable
	fitY                                        widget.Clickable
	yMode                                       widget.Enum
	span, timedLength                           stepper
	baselineWindow, noiseWindow, noiseK, levelK stepper
	alignment, rejectionMode                    widget.Enum
	showRaw, showRejected, showProcessed        widget.Bool
	showBaseline, showTimed, showMinMax         widget.Bool
	showDetector, showS9705, showLEDs           widget.Bool
	showDetectorDerived, showS9705Derived       widget.Bool
	derivedKind, derivedMethod, derivedUnit     widget.Enum
	derivedWindow                               stepper
	tracesButton                                widget.Clickable
	tracesOpen                                  bool
	tracesScrim, tracesPanel                    int
	s9705Gate                                   stepper
	stageRows                                   []*stageRow
	addStage                                    map[StageKind]*widget.Clickable
	filterList, acquisitionList                 widget.List
	processingList                              widget.List
	resultsList, mainList                       widget.List
	filterTab, acquisitionTab                   widget.Clickable
	processingTab                               widget.Clickable
	panelTab                                    string
	toolbarList                                 layout.List
	resultsShown                                int
	resultRows                                  []*resultRow
	heatmap                                     widget.Clickable
	cvFlag                                      stepper
	autoMode                                    widget.Enum
	autoSettle, autoReads, autoBreak            stepper
	testName                                    widget.Editor
	dialogAuto, dialogTemp                      widget.Bool
	tempInterval                                stepper
	dialogStart, dialogCancel                   widget.Clickable
	dialogOpen, dialogFocus                     bool
	dialogCycle                                 bool
	dialogScrim                                 int
	simulate, simulateInsert, bluetooth         widget.Clickable
	update, firmwareUpdate                      widget.Clickable
	flagText                                    widget.Editor
	flagButton                                  widget.Clickable
	heaterControls
	eventControls
	shapeControls
}

// s9705DisplaySamples is the status line's S9705 window: 10 s, so 2-10 Hz
// shows to ±0.1 Hz.
const s9705DisplaySamples = 10 * samplesPerSecond

// Tabs of the right column.
const (
	panelTabFilters     = "filters"
	panelTabAcquisition = "acquisition"
	panelTabProcessing  = "processing"
	panelTabHeater      = "heater"
	panelTabBoard       = "board"
)

// Timed-average modes (values of the mode radio buttons).
const (
	timedModeManual = "manual"
	timedModeAuto   = "auto"
)

// newControls sets the widgets from the saved settings.
func newControls(settings AppSettings) *controls {
	widgets := &controls{addStage: map[StageKind]*widget.Clickable{}}
	for _, kind := range stageKindsInOrder {
		widgets.addStage[kind] = new(widget.Clickable)
	}
	widgets.alignment.Value = string(settings.Processing.Alignment)
	widgets.rejectionMode.Value = string(settings.Processing.Rejection.Mode)
	widgets.showRaw.Value = settings.ShowRaw
	widgets.showRejected.Value = settings.ShowRejected
	widgets.showProcessed.Value = settings.ShowProcessed
	widgets.showBaseline.Value = settings.ShowBaseline
	widgets.showTimed.Value = settings.ShowTimed
	widgets.showMinMax.Value = settings.ShowMinMax
	widgets.showDetector.Value = settings.ShowDetector
	widgets.showS9705.Value = settings.ShowS9705
	widgets.showLEDs.Value = settings.ShowLEDs
	widgets.showDetectorDerived.Value = settings.ShowDetectorDerived
	widgets.showS9705Derived.Value = settings.ShowS9705Derived
	widgets.dialogTemp.Value = settings.PeriodicTemp
	widgets.derivedKind.Value = string(settings.Derived.Kind)
	widgets.derivedMethod.Value = string(settings.Derived.Method)
	widgets.derivedUnit.Value = string(settings.Derived.Unit)
	widgets.autoMode.Value = timedModeManual
	if settings.AutoMode {
		widgets.autoMode.Value = timedModeAuto
	}
	widgets.testName = widget.Editor{SingleLine: true, Submit: true}
	widgets.flagText = widget.Editor{SingleLine: true, Submit: true}
	widgets.filterList.Axis = layout.Vertical
	widgets.acquisitionList.Axis = layout.Vertical
	widgets.processingList.Axis = layout.Vertical
	widgets.panelTab = panelTabAcquisition
	widgets.resultsList.Axis = layout.Vertical
	widgets.mainList.Axis = layout.Vertical
	widgets.toolbarList.Alignment = layout.Middle
	widgets.initHeaterControls()
	widgets.initEventControls(settings.Events)
	widgets.initShapeControls(settings.Shapes)
	return widgets
}

// layoutWindow draws the whole window: header, graph area and side panel,
// with the test-name dialog on top while it is open.
func (application *App) layoutWindow(gtx C) D {
	application.handleKeys(gtx)
	paint.FillShape(gtx.Ops, colourWindow, clip.Rect{Max: gtx.Constraints.Max}.Op())
	dimensions := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(application.layoutHeader),
		layout.Flexed(1, func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Flexed(1, application.layoutMain),
				layout.Rigid(application.layoutPanel),
			)
		}),
	)
	application.layoutNameDialog(gtx)
	application.layoutConfirmDialog(gtx)
	return dimensions
}

// handleKeys: with the test-name dialog open, Enter confirms it and Escape
// cancels it. Otherwise Enter starts a timed average (or an automatic
// acquisition in auto mode), or, while a note is being edited, saves the
// note and leaves the field, or, in the User Flag field, places a flag and
// leaves the field, or, in a heater setting or the new event type, leaves
// the field (the window-wide Enter filter receives the key before
// the editors do). Space places a flag unless a text field has the focus,
// where it only types a space.
func (application *App) handleKeys(gtx C) {
	for {
		received, ok := gtx.Event(key.Filter{Name: key.NameReturn}, key.Filter{Name: key.NameEnter},
			key.Filter{Name: key.NameEscape}, key.Filter{Name: key.NameSpace})
		if !ok {
			break
		}
		keyEvent, isKey := received.(key.Event)
		if !isKey || keyEvent.State != key.Press {
			continue
		}
		if keyEvent.Name == key.NameSpace {
			if !application.widgets.dialogOpen && !application.widgets.confirmOpen && !application.editingText(gtx) {
				application.placeFlag()
			}
			continue
		}
		if application.widgets.confirmOpen {
			if keyEvent.Name == key.NameEscape {
				application.widgets.confirmOpen = false
			} else {
				application.confirm()
			}
			continue
		}
		if application.widgets.dialogOpen {
			if keyEvent.Name == key.NameEscape {
				application.widgets.dialogOpen = false
			} else {
				application.confirmNameDialog()
			}
			continue
		}
		if keyEvent.Name == key.NameEscape {
			continue
		}
		if gtx.Focused(&application.widgets.flagText) {
			application.placeFlag()
			gtx.Execute(key.FocusCmd{})
			continue
		}
		if application.editingHeaterText(gtx) || gtx.Focused(&application.widgets.trainNewType) {
			gtx.Execute(key.FocusCmd{})
			continue
		}
		if index, row, editing := application.focusedNote(gtx); editing {
			application.session.SetNote(index, row.note.Text())
			gtx.Execute(key.FocusCmd{})
			continue
		}
		application.startTimed()
	}
}

// editingText reports whether a text field in the window (User Flag, a
// result note, a heater setting or the new event type) has the focus.
func (application *App) editingText(gtx C) bool {
	_, _, editingNote := application.focusedNote(gtx)
	return editingNote || gtx.Focused(&application.widgets.flagText) || application.editingHeaterText(gtx) ||
		gtx.Focused(&application.widgets.trainNewType)
}

// focusedNote returns the table row whose note editor has the focus.
func (application *App) focusedNote(gtx C) (int, *resultRow, bool) {
	rows := application.widgets.resultRows
	for index := 0; index < min(len(rows), len(application.session.Timed)); index++ {
		if gtx.Focused(&rows[index].note) {
			return index, rows[index], true
		}
	}
	return 0, nil, false
}

// card draws content on a white rounded card with an optional title.
func (application *App) card(gtx C, title string, content layout.Widget) D {
	return layout.UniformInset(unit.Dp(6)).Layout(gtx, func(gtx C) D {
		return layout.Background{}.Layout(gtx,
			func(gtx C) D {
				paint.FillShape(gtx.Ops, colourCard,
					clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Min}, gtx.Dp(8)).Op(gtx.Ops))
				return D{Size: gtx.Constraints.Min}
			},
			func(gtx C) D {
				return layout.UniformInset(unit.Dp(12)).Layout(gtx, func(gtx C) D {
					if title == "" {
						return content(gtx)
					}
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							label := material.Subtitle2(application.theme, title)
							label.Font.Weight = 600
							return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, label.Layout)
						}),
						layout.Rigid(content),
					)
				})
			})
	})
}

// text is a body label in the given colour.
func (application *App) text(txt string, colour color.NRGBA) layout.Widget {
	return func(gtx C) D {
		label := material.Body2(application.theme, txt)
		label.Color = colour
		return label.Layout(gtx)
	}
}

// smallButton is a compact button.
func (application *App) smallButton(gtx C, button *widget.Clickable, txt string) D {
	return application.smallButtonStyle(button, txt).Layout(gtx)
}

// smallButtonStyle is the compact button's style, for callers that also
// set its colour.
func (application *App) smallButtonStyle(button *widget.Clickable, txt string) material.ButtonStyle {
	style := material.Button(application.theme, button, txt)
	style.TextSize = unit.Sp(13)
	style.Inset = layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(4), Left: unit.Dp(9), Right: unit.Dp(9)}
	return style
}

// borderedEditor draws a text field with a hint inside a thin rounded border.
func (application *App) borderedEditor(gtx C, field *widget.Editor, hint string) D {
	editor := material.Editor(application.theme, field, hint)
	editor.HintColor = colourBorder
	border := widget.Border{Color: colourBorder, Width: unit.Dp(1), CornerRadius: unit.Dp(4)}
	return border.Layout(gtx, func(gtx C) D {
		return layout.UniformInset(unit.Dp(6)).Layout(gtx, editor.Layout)
	})
}

// stepperRow lays out "label   - value +" and returns -1 / +1 when a button
// was pressed since the last frame.
func (application *App) stepperRow(gtx C, control *stepper, label, value string) (int, D) {
	direction := control.direction(gtx)
	dimensions := layout.Inset{Top: unit.Dp(2), Bottom: unit.Dp(2)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, application.text(label, colourMuted)),
			layout.Rigid(func(gtx C) D { return application.smallButton(gtx, &control.minus, "−") }),
			layout.Rigid(func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Dp(120)
				gtx.Constraints.Max.X = gtx.Constraints.Min.X
				return layout.Center.Layout(gtx, application.text(value, color.NRGBA{A: 255}))
			}),
			layout.Rigid(func(gtx C) D { return application.smallButton(gtx, &control.plus, "+") }),
		)
	})
	return direction, dimensions
}

// direction is -1 or +1 when the stepper's minus or plus was clicked, else 0.
func (control *stepper) direction(gtx C) int {
	direction := 0
	if control.minus.Clicked(gtx) {
		direction = -1
	}
	if control.plus.Clicked(gtx) {
		direction = 1
	}
	return direction
}

// toolbarTextSize is the one text size of the graph settings row, the size
// of its buttons.
const toolbarTextSize = unit.Sp(13)

// toolbarText is a label of the graph settings row in the given colour.
func (application *App) toolbarText(txt string, colour color.NRGBA) layout.Widget {
	return func(gtx C) D {
		label := material.Label(application.theme, toolbarTextSize, txt)
		label.Color = colour
		return label.Layout(gtx)
	}
}

// toolbarStepper is the graph settings row's compact stepper: its label,
// then minus, the value in a narrow box and plus; it returns the step
// direction as stepperRow does.
func (application *App) toolbarStepper(gtx C, control *stepper, label, value string) (int, D) {
	direction := control.direction(gtx)
	dimensions := layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(application.toolbarText(label, colourMuted)),
		layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
		layout.Rigid(func(gtx C) D { return application.smallButton(gtx, &control.minus, "−") }),
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Dp(52)
			gtx.Constraints.Max.X = gtx.Constraints.Min.X
			return layout.Center.Layout(gtx, application.toolbarText(value, color.NRGBA{A: 255}))
		}),
		layout.Rigid(func(gtx C) D { return application.smallButton(gtx, &control.plus, "+") }),
	)
	return direction, dimensions
}

// toolbarRadio is a radio button of the graph settings row, sized to its text.
func (application *App) toolbarRadio(group *widget.Enum, key, txt string) layout.Widget {
	style := material.RadioButton(application.theme, group, key, txt)
	style.TextSize, style.Size = toolbarTextSize, unit.Dp(20)
	return style.Layout
}

// layoutHeader shows the connection and the session files, with Open
// trace, Train events, Bluetooth, Live View, and in the diagnostic view Check ADC and
// Simulate. Start / Stop acquisition is in the Acquisition tab.
func (application *App) layoutHeader(gtx C) D {
	session := &application.session
	connection := "Searching for the sensor (USB) ..."
	connectionColour := colourWarning
	if application.bluetooth {
		connection = "Searching for a CATEM board over Bluetooth ..."
	}
	if application.connected {
		connection = fmt.Sprintf("Sensor on %s · %s", application.port, application.picoState)
		if application.picoVersion != "" {
			connection += " · fw " + application.picoVersion
		}
		connectionColour = colourGood
	}
	if application.simulating {
		connection = "SIMULATION (no sensor) · " + application.picoState
		connectionColour = colourWarning
	}
	details := fmt.Sprintf("Data folder %s", application.directory)
	if session.RawName != "" {
		details = fmt.Sprintf("%s · %s", application.directory, session.RawName)

		// An opened trace shows its own path; its link counters were not saved
		if session.OpenedPath != "" {
			details = "Opened " + session.OpenedPath
		}
		if !math.IsNaN(session.TempC) {
			details += fmt.Sprintf(" · board %.2f °C", session.TempC)
		}
		if session.RTD != "" {
			details += " · mainboard RTD " + session.RTD
		}
		if hz := session.S9705Hz(len(session.S9705)-1-s9705DisplaySamples, len(session.S9705)-1); !math.IsNaN(hz) {
			details += fmt.Sprintf(" · S9705 %.2f Hz", hz)
		}
		if session.OpenedPath == "" {
			details += fmt.Sprintf(" · gaps %d · timeouts %d · dropped %d", session.Gaps, session.Timeouts,
				session.Dropped)
		}
	}
	if application.widgets.liveView.Clicked(gtx) {
		application.toggleLiveView()
	}
	if application.widgets.openTrace.Clicked(gtx) {
		application.openTrace()
	}
	if application.widgets.checkADC.Clicked(gtx) {
		application.checkADC()
	}
	if application.widgets.simulate.Clicked(gtx) {
		application.toggleSimulation()
	}
	if application.widgets.bluetooth.Clicked(gtx) {
		application.toggleBluetooth()
	}
	if application.widgets.simulateInsert.Clicked(gtx) && application.simulating {
		application.pico.Send("insert")
	}
	if application.widgets.update.Clicked(gtx) {
		application.startUpdate()
	}
	if application.widgets.firmwareUpdate.Clicked(gtx) {
		application.startFirmwareUpdate()
	}
	return application.card(gtx, "", func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				label := material.H6(application.theme, "CATEM universal "+appVersion)
				return layout.Inset{Right: unit.Dp(20)}.Layout(gtx, label.Layout)
			}),
			layout.Flexed(1, func(gtx C) D {
				lines := []layout.FlexChild{
					layout.Rigid(application.text(connection, connectionColour)),
					layout.Rigid(application.text(details, colourMuted)),
				}
				message := application.message
				if session.FileError != "" {
					message = "FILE ERROR: " + session.FileError
				}
				if message != "" {
					lines = append(lines, layout.Rigid(application.text(message, colourWarning)))
				}
				if application.simulating {
					lines = append(lines, layout.Rigid(application.text(
						"Simulated signal; nothing is saved. Insert = a cuvette change.", colourWarning)))
				}
				if application.liveViewing() {
					lines = append(lines, layout.Rigid(application.text(
						"LIVE VIEW: nothing is saved. Start acquisition to record from here.", colourWarning)))
				}
				if release := application.updater.release; release != nil && !application.updater.running {
					lines = append(lines, layout.Rigid(application.text(
						"Version "+release.Version()+" is available; it can be installed while nothing runs.",
						colourGood)))
				}
				if application.firmwareOffered() && !application.firmware.running {
					lines = append(lines, layout.Rigid(application.text(
						"Board firmware "+application.firmware.version+
							" is available; it can be installed while nothing runs.", colourGood)))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, lines...)
			}),
			layout.Rigid(application.layoutOpenTraceButton),
			layout.Rigid(application.layoutTrainButton),
			layout.Rigid(application.layoutCheckADCButton),
			layout.Rigid(application.layoutBluetoothButton),
			layout.Rigid(application.layoutSimulationButtons),
			layout.Rigid(application.layoutLiveViewButton),
			layout.Rigid(application.layoutUpdateButton),
			layout.Rigid(application.layoutFirmwareButton),
		)
	})
}

// layoutUpdateButton: "Update to X" while a newer release is available;
// disabled while something runs or the update downloads.
func (application *App) layoutUpdateButton(gtx C) D {
	release := application.updater.release
	if release == nil {
		return D{}
	}
	if !application.canUpdate() {
		gtx = gtx.Disabled()
	}
	button := material.Button(application.theme, &application.widgets.update, "Update to "+release.Version())
	return layout.Inset{Right: unit.Dp(12)}.Layout(gtx, button.Layout)
}

// layoutFirmwareButton: "Update firmware to X" while the board's firmware is
// older than the latest firmware release (or a failed flash can be tried
// again); disabled while something runs or the firmware is being written.
func (application *App) layoutFirmwareButton(gtx C) D {
	if !application.firmwareOffered() {
		return D{}
	}
	if !application.canUpdateFirmware() {
		gtx = gtx.Disabled()
	}
	label := "Update firmware to " + application.firmware.version
	button := material.Button(application.theme, &application.widgets.firmwareUpdate, label)
	return layout.Inset{Right: unit.Dp(12)}.Layout(gtx, button.Layout)
}

// layoutOpenTraceButton: "Open trace" opens a saved raw CSV for review;
// disabled while acquiring or while its file dialog is open.
func (application *App) layoutOpenTraceButton(gtx C) D {
	if application.session.Active || application.openingTrace {
		gtx = gtx.Disabled()
	}
	button := material.Button(application.theme, &application.widgets.openTrace, "Open trace")
	return layout.Inset{Right: unit.Dp(12)}.Layout(gtx, button.Layout)
}

// layoutCheckADCButton: "Check ADC" runs the Pico's ADC self-test; shown
// only in the diagnostic view, enabled only while connected to a real Pico
// with nothing running.
func (application *App) layoutCheckADCButton(gtx C) D {
	if !application.showDiagnostics {
		return D{}
	}
	if !application.canCheckADC() {
		gtx = gtx.Disabled()
	}
	button := material.Button(application.theme, &application.widgets.checkADC, "Check ADC")
	return layout.Inset{Right: unit.Dp(12)}.Layout(gtx, button.Layout)
}

// layoutLiveViewButton: "Live View" when nothing is running, "Stop live
// view" while it runs; disabled while recording or with no Pico.
func (application *App) layoutLiveViewButton(gtx C) D {
	caption := "Live View"
	if application.liveViewing() {
		caption = "Stop live view"
	}
	if application.recording() || (!application.session.Active && !application.connected) {
		gtx = gtx.Disabled()
	}
	button := material.Button(application.theme, &application.widgets.liveView, caption)
	return layout.Inset{Right: unit.Dp(12)}.Layout(gtx, button.Layout)
}

// layoutBluetoothButton: "Bluetooth" while no sensor is on USB and nothing
// is simulated; "End Bluetooth" while the Bluetooth link is on.
func (application *App) layoutBluetoothButton(gtx C) D {
	if application.simulating || (application.connected && !application.bluetooth) {
		return D{}
	}
	caption := "Bluetooth"
	if application.bluetooth {
		caption = "End Bluetooth"
	}
	button := material.Button(application.theme, &application.widgets.bluetooth, caption)
	return layout.Inset{Right: unit.Dp(12)}.Layout(gtx, button.Layout)
}

// layoutSimulationButtons: "Simulate" in the diagnostic view while no sensor
// is connected and Bluetooth is off; while simulating, in every view,
// "Simulate insert" and "End simulation".
func (application *App) layoutSimulationButtons(gtx C) D {
	widgets := application.widgets
	if !application.simulating && (application.connected || application.bluetooth || !application.showDiagnostics) {
		return D{}
	}
	caption := "Simulate"
	children := []layout.FlexChild{}
	if application.simulating {
		caption = "End simulation"
		children = append(children, layout.Rigid(func(gtx C) D {
			if !application.session.Active {
				gtx = gtx.Disabled()
			}
			return material.Button(application.theme, &widgets.simulateInsert, "Simulate insert").Layout(gtx)
		}), layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout))
	}
	children = append(children,
		layout.Rigid(func(gtx C) D { return material.Button(application.theme, &widgets.simulate, caption).Layout(gtx) }),
		layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout))
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

// Main column sizes: how much of the table peeks out below the graph, the
// smallest graph height, and the table height, enough for
// visibleResultRows rows below its title and column headers.
const (
	tablePeek         = unit.Dp(70)
	minimumGraphSize  = unit.Dp(360)
	visibleResultRows = 20
	resultRowHeight   = unit.Dp(19)
	tableChrome       = unit.Dp(110)
)

// layoutMain is the left side as a scrolling page: reading panel and
// toolbar (the graph settings, right above the graph), then the graph filling the window except for the top of the table
// peeking out, then the table, tall enough for 20 rows. The page scrolls first; the table only
// scrolls itself once it holds more rows than it shows. The mouse wheel over
// the graph still zooms time, so the page scrolls with the wheel over the
// toolbar or table, or with its scrollbar.
func (application *App) layoutMain(gtx C) D {
	viewport := gtx.Constraints.Max
	width := viewport.X - gtx.Dp(14)
	sections := []layout.Widget{
		func(gtx C) D {
			dimensions := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(application.layoutReading),
				layout.Rigid(application.layoutToolbar),
			)
			application.toolbarHeight = dimensions.Size.Y
			return dimensions
		},
		func(gtx C) D {
			height := max(viewport.Y-application.toolbarHeight-gtx.Dp(tablePeek), gtx.Dp(minimumGraphSize))
			gtx.Constraints = layout.Exact(image.Pt(width, height))
			return application.card(gtx, "", func(gtx C) D {
				gtx.Constraints.Min = gtx.Constraints.Max
				if application.showDiagnostics {
					return application.layoutDiagnostics(gtx)
				}
				return application.graph.Layout(gtx, application.theme, application.graphData())
			})
		},
		func(gtx C) D {
			height := gtx.Dp(tableChrome) + visibleResultRows*gtx.Dp(resultRowHeight)
			gtx.Constraints = layout.Exact(image.Pt(width, height))
			return application.layoutResults(gtx)
		},
	}
	return material.List(application.theme, &application.widgets.mainList).Layout(gtx, len(sections),
		func(gtx C, index int) D { return sections[index](gtx) })
}

// graphData gathers the series and flags for the graph; each Processed trace
// is only calculated while it is shown.
func (application *App) graphData() GraphData {
	settings := application.settings
	result := application.processor.result
	session := &application.session
	s9705Hz := application.s9705Values()
	var detectorDerived, s9705Derived []float64
	if settings.ShowDetector && settings.ShowDetectorDerived {
		detectorDerived = derivedTrace(result.processed, settings.Derived)
	}
	if settings.ShowS9705 && settings.ShowS9705Derived {
		s9705Derived = derivedTrace(s9705Hz, settings.Derived)
	}
	return GraphData{
		Raw:                 application.session.Raw,
		Kept:                result.kept,
		Processed:           result.processed,
		Baseline:            result.baseline,
		Rejected:            result.rejected,
		Timed:               application.session.Timed,
		Pending:             application.session.Pending,
		Flags:               slices.Concat(application.session.Flags, application.session.TempMarks),
		ProvisionalFrom:     application.processor.ProvisionalFrom(settings.Processing),
		SpanSeconds:         settings.SpanSeconds,
		ShowRaw:             settings.ShowRaw,
		ShowRejected:        settings.ShowRejected,
		ShowProcessed:       settings.ShowProcessed,
		ShowBaseline:        settings.ShowBaseline,
		ShowTimed:           settings.ShowTimed,
		ShowMinMax:          settings.ShowMinMax,
		S9705Hz:             s9705Hz,
		HasS9705:            application.s9705Trace.found,
		ShowDetector:        settings.ShowDetector,
		ShowS9705:           settings.ShowS9705,
		DetectorDerived:     detectorDerived,
		S9705Derived:        s9705Derived,
		ShowDetectorDerived: settings.ShowDetectorDerived,
		ShowS9705Derived:    settings.ShowS9705Derived,
		DetectorUnit:        settings.Derived.unitText("fA", "fC"),
		S9705Unit:           settings.Derived.unitText("Hz", "edges"),
		LEDSpans:            session.LEDSpans,
		ShowLEDs:            settings.ShowLEDs,
		EventSpans:          eventSpans(session.Events, session.ShapeEvents),
	}
}

// latestValue is the newest non-missing value of a series.
func latestValue(values []float64) float64 {
	for index := len(values) - 1; index >= 0 && index >= len(values)-samplesPerSecond; index-- {
		if !math.IsNaN(values[index]) {
			return values[index]
		}
	}
	return math.NaN()
}

// layoutToolbar: one compact row of the graph settings: view span, live and
// diagnostics; the S9705 gate; the y axis mode with Fit; at the right end
// the Traces dropdown (each sensor and its traces on or off). On a narrow
// window the controls on the left scroll sideways rather than being cut off.
func (application *App) layoutToolbar(gtx C) D {
	settings := &application.settings
	widgets := application.widgets
	graph := &application.graph
	if widgets.live.Clicked(gtx) {
		graph.Follow = true
	}
	if widgets.diagnosticsToggle.Clicked(gtx) {
		application.showDiagnostics = !application.showDiagnostics
		application.diagnosticsTime = time.Time{}
	}

	// Y axis: the radio buttons follow the graph, which Shift+wheel / Shift+drag (and Shift+Cmd+wheel) also freeze
	if widgets.yMode.Update(gtx) {
		if widgets.yMode.Value == "frozen" {
			graph.FreezeY()
		} else {
			graph.DynamicY()
		}
	}
	if widgets.fitY.Clicked(gtx) {
		graph.FitY()
	}
	widgets.yMode.Value = "dynamic"
	if graph.YHeld() {
		widgets.yMode.Value = "frozen"
	}
	for _, toggle := range []struct {
		widget *widget.Bool
		value  *bool
	}{
		{&widgets.showRaw, &settings.ShowRaw}, {&widgets.showRejected, &settings.ShowRejected},
		{&widgets.showProcessed, &settings.ShowProcessed}, {&widgets.showBaseline, &settings.ShowBaseline},
		{&widgets.showTimed, &settings.ShowTimed}, {&widgets.showMinMax, &settings.ShowMinMax},
		{&widgets.showDetector, &settings.ShowDetector}, {&widgets.showS9705, &settings.ShowS9705},
		{&widgets.showDetectorDerived, &settings.ShowDetectorDerived}, {&widgets.showS9705Derived, &settings.ShowS9705Derived},
		{&widgets.showLEDs, &settings.ShowLEDs},
	} {
		if toggle.widget.Update(gtx) {
			*toggle.value = toggle.widget.Value
			application.settingsChanged()
		}
	}

	// The row's items, left to right
	gap := layout.Spacer{Width: unit.Dp(6)}.Layout
	items := []layout.Widget{
		func(gtx C) D {
			direction, dimensions := application.toolbarStepper(gtx, &widgets.span, "View",
				formatSpan(settings.SpanSeconds))
			if direction != 0 {
				settings.SpanSeconds = stepLadder(ladderSpanSeconds, settings.SpanSeconds, direction)
				graph.Follow = true
				application.settingsChanged()
			}
			return dimensions
		},
		gap,
		func(gtx C) D {
			caption := "Live"
			if !graph.Follow {
				caption = "Back to live"
			}
			button := application.smallButtonStyle(&widgets.live, caption)
			if graph.Follow {
				button.Background = colourMuted
			}
			return button.Layout(gtx)
		},
		gap,
		func(gtx C) D {
			caption := "Diag"
			if application.showDiagnostics {
				caption = "Back to graph"
			}
			button := application.smallButtonStyle(&widgets.diagnosticsToggle, caption)
			if application.showDiagnostics {
				button.Background = colourGood
			}
			return button.Layout(gtx)
		},
		application.divider,
		func(gtx C) D {
			direction, dimensions := application.toolbarStepper(gtx, &widgets.s9705Gate, "Gate",
				formatSpan(settings.S9705GateSec))
			if direction != 0 {
				settings.S9705GateSec = stepLadder(ladderGateSeconds, settings.S9705GateSec, direction)
				application.settingsChanged()
			}
			return dimensions
		},
		application.divider,
		application.toolbarText("Y", colourMuted),
		gap,
		application.toolbarRadio(&widgets.yMode, "dynamic", "Dyn"),
		application.toolbarRadio(&widgets.yMode, "frozen", "Frz"),
		gap,
		func(gtx C) D { return application.smallButton(gtx, &widgets.fitY, "Fit") },
	}

	// The controls on the left (scrolling sideways when the window is narrow), Traces on the right
	return application.card(gtx, "", func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				return widgets.toolbarList.Layout(gtx, len(items), func(gtx C, index int) D { return items[index](gtx) })
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
			layout.Rigid(application.layoutTracesMenu),
		)
	})
}

// layoutTracesMenu: the "Traces" button with a down arrow; while open, the
// traces panel below it (layoutTracesPanel), drawn over the window after
// everything else.
func (application *App) layoutTracesMenu(gtx C) D {
	widgets := application.widgets
	if widgets.tracesButton.Clicked(gtx) {
		widgets.tracesOpen = !widgets.tracesOpen
	}
	style := material.ButtonLayout(application.theme, &widgets.tracesButton)
	style.CornerRadius = unit.Dp(4)
	dimensions := style.Layout(gtx, func(gtx C) D {
		inset := layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(4), Left: unit.Dp(9), Right: unit.Dp(9)}
		return inset.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					label := material.Label(application.theme, toolbarTextSize, "Traces")
					label.Color = application.theme.Palette.ContrastFg
					return label.Layout(gtx)
				}),
				layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
				layout.Rigid(func(gtx C) D { return application.downArrow(gtx) }),
			)
		})
	})
	if widgets.tracesOpen {
		macro := op.Record(gtx.Ops)
		application.layoutTracesPanel(gtx, dimensions.Size)
		op.Defer(gtx.Ops, macro.Stop())
	}
	return dimensions
}

// downArrow is a small filled triangle pointing down, in the button text colour.
func (application *App) downArrow(gtx C) D {
	width, height := float32(gtx.Dp(8)), float32(gtx.Dp(5))
	var path clip.Path
	path.Begin(gtx.Ops)
	path.MoveTo(f32.Pt(0, 0))
	path.LineTo(f32.Pt(width, 0))
	path.LineTo(f32.Pt(width/2, height))
	path.Close()
	paint.FillShape(gtx.Ops, application.theme.Palette.ContrastFg, clip.Outline{Path: path.End()}.Op())
	return D{Size: image.Pt(int(width), int(height))}
}

// layoutTracesPanel: the open Traces dropdown, below the button (of size
// button) with their right edges lined up: the light detector with its traces indented under it (greyed while
// it is off), then the S9705 with its Processed trace likewise, then the LED on-spans. A press anywhere outside the panel closes it;
// presses on the panel itself are kept from doing so.
func (application *App) layoutTracesPanel(gtx C, button image.Point) {
	widgets := application.widgets

	// Click catcher over the whole window, under the panel
	scrim := clip.Rect{Min: image.Pt(-1<<15, -1<<15), Max: image.Pt(1<<15, 1<<15)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &widgets.tracesScrim)
	for {
		received, ok := gtx.Event(pointer.Filter{Target: &widgets.tracesScrim, Kinds: pointer.Press})
		if !ok {
			break
		}
		if press, isPointer := received.(pointer.Event); isPointer && press.Kind == pointer.Press {
			widgets.tracesOpen = false
		}
	}
	scrim.Pop()

	gtx.Constraints = layout.Constraints{Max: image.Pt(gtx.Dp(260), gtx.Dp(400))}
	check := func(value *widget.Bool, caption string, indented, enabled bool) layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			if !enabled {
				gtx = gtx.Disabled()
			}
			inset := layout.Inset{Top: unit.Dp(2), Bottom: unit.Dp(2)}
			if indented {
				inset.Left = unit.Dp(24)
			}
			style := material.CheckBox(application.theme, value, caption)
			style.TextSize, style.Size = toolbarTextSize, unit.Dp(20)
			return inset.Layout(gtx, style.Layout)
		})
	}
	detector := widgets.showDetector.Value
	macro := op.Record(gtx.Ops)
	dimensions := layout.UniformInset(unit.Dp(10)).Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			check(&widgets.showDetector, "Light detector", false, true),
			check(&widgets.showRaw, "Raw", true, detector),
			check(&widgets.showRejected, "Rejected", true, detector),
			check(&widgets.showProcessed, "Filtered", true, detector),
			check(&widgets.showBaseline, "Baseline", true, detector),
			check(&widgets.showTimed, "Timed averages", true, detector),
			check(&widgets.showDetectorDerived, "Processed", true, detector),
			check(&widgets.showS9705, "S9705", false, true),
			check(&widgets.showS9705Derived, "Processed", true, widgets.showS9705.Value),
			check(&widgets.showLEDs, "LED on (red/blue)", false, true),
		)
	})
	content := macro.Stop()
	defer op.Offset(image.Pt(button.X-dimensions.Size.X, button.Y+gtx.Dp(4))).Push(gtx.Ops).Pop()

	// The panel: a white rounded box with a border, which keeps presses from the catcher
	box := image.Rectangle{Max: dimensions.Size}
	radius := gtx.Dp(6)
	panelArea := clip.UniformRRect(box, radius).Push(gtx.Ops)
	event.Op(gtx.Ops, &widgets.tracesPanel)
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &widgets.tracesPanel, Kinds: pointer.Press}); !ok {
			break
		}
	}
	paint.FillShape(gtx.Ops, colourCard, clip.UniformRRect(box, radius).Op(gtx.Ops))
	panelArea.Pop()
	paint.FillShape(gtx.Ops, colourBorder, clip.Stroke{Path: clip.UniformRRect(box, radius).Path(gtx.Ops),
		Width: float32(gtx.Dp(1))}.Op())
	content.Add(gtx.Ops)
}

// divider is a thin vertical line between groups of controls.
func (application *App) divider(gtx C) D {
	return layout.Inset{Left: unit.Dp(10), Right: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
		size := image.Pt(gtx.Dp(1), gtx.Dp(22))
		paint.FillShape(gtx.Ops, colourBorder, clip.Rect{Max: size}.Op())
		return D{Size: size}
	})
}

// layoutReading: the stability eye, the newest processed and raw values and
// the stability on the left; the statistics of the visible graph window on
// the right.
func (application *App) layoutReading(gtx C) D {
	return application.card(gtx, "", func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(application.layoutStabilityEye),
			layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
			layout.Rigid(func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Dp(280)
				processed := latestValue(application.processor.result.processed)
				raw := latestValue(application.session.Raw)
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						label := material.H5(application.theme, formatValue(processed))
						label.Color, label.Font.Typeface = colourProcessed, monospaceTypeface
						return label.Layout(gtx)
					}),
					layout.Rigid(application.cellText("filtered · raw "+formatValue(raw), colourMuted, text.Start,
						monospaceTypeface)),
					layout.Rigid(application.text(application.stabilityText(), application.stabilityColour())),
				)
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(16)}.Layout),
			layout.Flexed(1, application.layoutViewStats),
		)
	})
}

// shortcutKeyName is the key Gio's shortcut modifier stands for: Cmd on the
// Mac, Ctrl elsewhere.
func shortcutKeyName() string {
	if runtime.GOOS == "darwin" {
		return "Cmd"
	}
	return "Ctrl"
}

// monospaceTypeface is the bundled Go Mono font: every digit has the same
// width, so changing numbers do not shift.
const monospaceTypeface = "Go Mono"

// Statistics grid columns: titles and relative widths.
var (
	viewStatsTitles  = []string{"", "mean", "± sd", "SEM", "CV", "min", "max", "p-p", "noise sd", "drift / min"}
	viewStatsWeights = []float32{1.0, 1.1, 0.7, 0.7, 0.8, 1.0, 1.0, 0.7, 0.8, 0.9}
)

// layoutViewStats: a grid of the statistics of the kept raw samples and the
// processed signal in the visible graph window (numbers in monospace, 0
// where unknown; noise is only estimated for raw), then one line with the
// window's length and sample counts, the min/max lines toggle and a hint.
// Values are in fA.
func (application *App) layoutViewStats(gtx C) D {
	session := &application.session
	result := application.processor.result
	first, last := application.graph.VisibleRange(len(session.Raw))
	stats := viewStatistics(session.Raw, result.kept, result.processed, result.rejected, first, last)

	// One series as grid cells
	cells := func(name string, series SeriesStats, noise string) []string {
		return []string{name, statText(series.Mean, 2), statText(series.Sd, 2), statText(series.Sem, 3),
			percentText(series.Cv), statText(series.Min, 1), statText(series.Max, 1),
			statText(series.Max-series.Min, 2), noise, driftText(series.DriftPerMinute)}
	}
	minMaxToggle := material.CheckBox(application.theme, &application.widgets.showMinMax, "Min/max lines")
	minMaxToggle.Size, minMaxToggle.TextSize = unit.Dp(18), unit.Sp(13)
	minMaxToggle.Color = colourMuted
	rawColour := colourRaw
	rawColour.A = 255
	counts := fmt.Sprintf("%.2f s · %d samples · %d rejected", float64(stats.Samples)/samplesPerSecond,
		stats.Samples, stats.Rejected)
	if stats.Rejected > 0 {
		counts += fmt.Sprintf(" (%.1f %%)", stats.RejectedPercent())
	}
	counts += fmt.Sprintf(" · %d missing · fA", stats.Missing)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return application.gridRow(gtx, viewStatsTitles, colourMuted, colourMuted, "") }),
		layout.Rigid(func(gtx C) D {
			return application.gridRow(gtx, cells("Raw", stats.Raw, statText(stats.Raw.Noise, 2)), rawColour,
				color.NRGBA{A: 255}, monospaceTypeface)
		}),
		layout.Rigid(func(gtx C) D {
			return application.gridRow(gtx, cells("Filtered", stats.Processed, ""), colourProcessed,
				color.NRGBA{A: 255}, monospaceTypeface)
		}),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, application.cellText(counts, colourMuted, text.Start, "")),
					layout.Rigid(minMaxToggle.Layout),
					layout.Rigid(layout.Spacer{Width: unit.Dp(16)}.Layout),
					layout.Rigid(application.cellText("Shift + wheel / drag: fA · Shift + "+shortcutKeyName()+
						" + wheel: Hz", colourMuted, text.End, "")),
				)
			})
		}),
	)
}

// gridRow lays out one row of the statistics grid: the name cell on the
// left in nameColour, the value cells right-aligned in valueColour and
// valueTypeface ("" = the normal font).
func (application *App) gridRow(gtx C, cells []string, nameColour, valueColour color.NRGBA,
	valueTypeface font.Typeface) D {
	children := make([]layout.FlexChild, len(cells))
	for column, cell := range cells {
		colour, alignment, typeface := valueColour, text.End, valueTypeface
		if column == 0 {
			colour, alignment, typeface = nameColour, text.Start, ""
		}
		children[column] = layout.Flexed(viewStatsWeights[column], func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Inset{Left: unit.Dp(6)}.Layout(gtx, application.cellText(cell, colour, alignment, typeface))
		})
	}
	return layout.Flex{}.Layout(gtx, children...)
}

// cellText is one line of small text in typeface ("" = the normal font)
// that never wraps (a too-long text ends in "…"), aligned within its
// minimum width.
func (application *App) cellText(txt string, colour color.NRGBA, alignment text.Alignment,
	typeface font.Typeface) layout.Widget {
	return func(gtx C) D {
		label := material.Body2(application.theme, txt)
		label.Color, label.Alignment, label.MaxLines = colour, alignment, 1
		if typeface != "" {
			label.Font.Typeface = typeface
		}
		return label.Layout(gtx)
	}
}

// statText formats a statistic in fA with the given decimals, 0 when
// unknown, so the cell keeps its shape.
func statText(value float64, decimals int) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		value = 0
	}
	return formatFemtoamps(value, decimals)
}

// percentText formats a percentage, 0 when unknown.
func percentText(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		value = 0
	}
	return fmt.Sprintf("%.3f %%", value)
}

// driftText formats a drift with its sign, 0 when unknown.
func driftText(value float64) string {
	if value > 0 {
		return "+" + statText(value, 2)
	}
	return statText(value, 2)
}

// stabilityText describes the stability of the newest timed-length stretch.
func (application *App) stabilityText() string {
	stability := application.stability
	switch {
	case !application.session.Active:
		return ""
	case !stability.Known:
		return fmt.Sprintf("stability: waiting for %g s of data", application.settings.TimedSeconds)
	case stability.Stable:
		return fmt.Sprintf("stable · drift %.2f × noise sd over %g s", stability.DriftInNoise(),
			application.settings.TimedSeconds)
	}
	return fmt.Sprintf("drifting · %.2f × noise sd over %g s", stability.DriftInNoise(),
		application.settings.TimedSeconds)
}

// stabilityColour is green while stable, muted otherwise.
func (application *App) stabilityColour() color.NRGBA {
	if application.stability.Stable {
		return colourGood
	}
	return colourMuted
}

// layoutStabilityEye draws the eye: green and open while the reading is
// stable, grey and crossed out otherwise.
func (application *App) layoutStabilityEye(gtx C) D {
	size := gtx.Dp(40)
	stable := application.stability.Stable
	colour := colourGood
	if !stable {
		colour = colourBorder
	}
	width, height := float32(size), float32(size)
	middle := height / 2
	stroke := float32(gtx.Dp(3))

	// Almond outline: two curves between the eye corners
	var outline clip.Path
	outline.Begin(gtx.Ops)
	outline.MoveTo(f32.Pt(width*0.06, middle))
	outline.QuadTo(f32.Pt(width/2, middle-height*0.62), f32.Pt(width*0.94, middle))
	outline.QuadTo(f32.Pt(width/2, middle+height*0.62), f32.Pt(width*0.06, middle))
	outline.Close()
	paint.FillShape(gtx.Ops, colour, clip.Stroke{Path: outline.End(), Width: stroke}.Op())

	// Iris
	radius := int(height * 0.17)
	center := image.Pt(size/2, int(middle))
	iris := image.Rect(center.X-radius, center.Y-radius, center.X+radius, center.Y+radius)
	paint.FillShape(gtx.Ops, colour, clip.Ellipse(iris).Op(gtx.Ops))

	// Strike-through while not stable
	if !stable {
		var strike clip.Path
		strike.Begin(gtx.Ops)
		strike.MoveTo(f32.Pt(width*0.12, height*0.88))
		strike.LineTo(f32.Pt(width*0.88, height*0.12))
		paint.FillShape(gtx.Ops, colour, clip.Stroke{Path: strike.End(), Width: stroke}.Op())
	}
	return D{Size: image.Pt(size, size)}
}

// formatSpan names a view span ("all" for 0).
func formatSpan(seconds float64) string {
	switch {
	case seconds <= 0:
		return "all"
	case seconds < 60:
		return fmt.Sprintf("%g s", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%g min", seconds/60)
	}
	return fmt.Sprintf("%g h", seconds/3600)
}

// formatWindow shows a window length in seconds and the samples it covers.
func formatWindow(seconds float64, alignment Alignment) string {
	samples := secondsToSamples(seconds)
	if alignment == AlignCentred {
		samples = samples/2*2 + 1
	}
	return fmt.Sprintf("%g s · %d", seconds, samples)
}

// processedColumns marks the table columns computed from the processed
// signal (mean processed, sd processed); colourProcessedShade is their band.
// The heatmap runs from colourHeatLow to colourHeatHigh; a flagged CV cell
// is amber.
var (
	processedColumns     = map[int]bool{5: true, 6: true}
	colourProcessedShade = color.NRGBA{R: 26, G: 86, B: 190, A: 24}
	colourHeatLow        = color.NRGBA{R: 234, G: 241, B: 251, A: 255}
	colourHeatHigh       = color.NRGBA{R: 26, G: 86, B: 190, A: 255}
	colourCVFlag         = color.NRGBA{R: 242, G: 177, B: 52, A: 110}
	colourCVFlagText     = color.NRGBA{R: 140, G: 80, B: 0, A: 255}
)

// Table columns that the heatmap and the CV flag colour.
const (
	columnMeanProcessed = 5
	columnSdProcessed   = 6
)

// cellColour is the background (transparent = none) and text colour of one cell.
type cellColour struct {
	background, text color.NRGBA
}

// heatColour blends from the low to the high heatmap colour, fraction 0 .. 1.
func heatColour(fraction float64) color.NRGBA {
	blend := func(low, high uint8) uint8 {
		return uint8(math.Round(float64(low) + fraction*(float64(high)-float64(low))))
	}
	return color.NRGBA{R: blend(colourHeatLow.R, colourHeatHigh.R), G: blend(colourHeatLow.G, colourHeatHigh.G),
		B: blend(colourHeatLow.B, colourHeatHigh.B), A: 255}
}

// heatRange is the lowest and highest processed mean in the table; found is
// false when there is none.
func heatRange(results []TimedResult) (low, high float64, found bool) {
	low, high = math.Inf(1), math.Inf(-1)
	for _, result := range results {
		if !math.IsNaN(result.MeanProcessed) {
			low, high = math.Min(low, result.MeanProcessed), math.Max(high, result.MeanProcessed)
		}
	}
	return low, high, !math.IsInf(low, 1)
}

// cellColours colours one table row: the processed columns sit on the blue
// band; with the heatmap on, the processed mean is coloured by its place
// between the table's lowest and highest mean (deep colours get white text),
// and an sd processed above the CV flag (sd / |mean|) turns amber. result is
// nil for the header.
func (application *App) cellColours(result *TimedResult, low, high float64) [resultColumns]cellColour {
	var colours [resultColumns]cellColour
	for column := range colours {
		colours[column].text = color.NRGBA{A: 255}
		if result == nil {
			colours[column].text = colourMuted
		}
		if processedColumns[column] {
			colours[column].background = colourProcessedShade
		}
	}
	if result == nil || !application.settings.Heatmap || math.IsNaN(result.MeanProcessed) {
		return colours
	}
	fraction := 0.5
	if high > low {
		fraction = (result.MeanProcessed - low) / (high - low)
	}
	colours[columnMeanProcessed].background = heatColour(fraction)
	if fraction > 0.55 {
		colours[columnMeanProcessed].text = colourCard
	}
	if result.MeanProcessed != 0 &&
		result.SdProcessed/math.Abs(result.MeanProcessed)*100 > application.settings.CVFlagPercent {
		colours[columnSdProcessed] = cellColour{background: colourCVFlag, text: colourCVFlagText}
	}
	return colours
}

// resultColumns is the number of number columns in the timed averages table
// (the note column comes after them).
const resultColumns = 8

// resultRow holds one table row's selectable cells, its note editor and
// when the note was last edited.
type resultRow struct {
	cells    [resultColumns]widget.Selectable
	note     widget.Editor
	lastEdit time.Time
}

// noteSaveDelay is how long after the last keystroke a changed note is saved.
const noteSaveDelay = time.Second

// layoutResults is the table of timed averages, oldest at the top. A short
// list starts at the top; each new result scrolls the list to it at the
// bottom, and between results the list scrolls freely. Every number cell is
// selectable text (copy with Cmd+C / Ctrl+C); the last column is an editable
// note.
func (application *App) layoutResults(gtx C) D {
	results := application.session.Timed
	widgets := application.widgets
	if len(results) > widgets.resultsShown {
		widgets.resultsList.ScrollTo(len(results) - 1)
	}
	widgets.resultsShown = len(results)
	for len(widgets.resultRows) < len(results) {
		row := &resultRow{note: widget.Editor{SingleLine: true, Submit: true}}
		row.note.SetText(results[len(widgets.resultRows)].Note)
		widgets.resultRows = append(widgets.resultRows, row)
	}
	for index, row := range widgets.resultRows[:len(results)] {
		application.updateNote(gtx, index, row)
	}
	return application.card(gtx, "", func(gtx C) D {
		weights := []float32{0.4, 0.9, 0.6, 1.2, 0.8, 1.4, 1, 1.3, 2.6}

		low, high, _ := heatRange(results)

		// One table row: the number cells, selectable in result rows, then
		// the note (its editor in result rows, its title in the header)
		row := func(gtx C, cells []string, colours [resultColumns]cellColour, result *resultRow) D {
			children := make([]layout.FlexChild, 0, len(cells)+1)
			for column, cell := range cells {
				children = append(children, layout.Flexed(weights[column], func(gtx C) D {
					label := material.Body2(application.theme, cell)
					label.Color = colours[column].text
					if result != nil {
						label.State = &result.cells[column]
					}
					if colours[column].background.A == 0 {
						return label.Layout(gtx)
					}

					// A coloured cell fills its whole column width
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return layout.Background{}.Layout(gtx,
						func(gtx C) D {
							paint.FillShape(gtx.Ops, colours[column].background, clip.Rect{Max: gtx.Constraints.Min}.Op())
							return D{Size: gtx.Constraints.Min}
						},
						func(gtx C) D {
							return layout.Inset{Left: unit.Dp(6)}.Layout(gtx, label.Layout)
						})
				}))
			}
			children = append(children, layout.Flexed(weights[resultColumns], func(gtx C) D {
				if result == nil {
					return application.text("note", colourMuted)(gtx)
				}
				editor := material.Editor(application.theme, &result.note, "add note")
				editor.TextSize = unit.Sp(14)
				editor.HintColor = colourBorder
				return editor.Layout(gtx)
			}))
			return layout.Flex{}.Layout(gtx, children...)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							label := material.Subtitle2(application.theme, "Timed averages")
							label.Font.Weight = 600
							return label.Layout(gtx)
						}),
						layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 0)} }),
						layout.Rigid(application.layoutHeatmapControls),
					)
				})
			}),
			layout.Rigid(func(gtx C) D {
				return row(gtx, []string{"#", "start", "length", "mean kept fA", "sd kept", "mean filtered fA",
					"sd filtered", "used / rej / miss"}, application.cellColours(nil, low, high), nil)
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(3)}.Layout(gtx, func(gtx C) D {
					rule := image.Rect(0, 0, gtx.Constraints.Max.X, gtx.Dp(1))
					paint.FillShape(gtx.Ops, colourBorder, clip.Rect(rule).Op())
					return D{Size: rule.Max}
				})
			}),
			layout.Rigid(func(gtx C) D {
				if len(results) > 0 {
					return D{}
				}
				return application.text("None yet. Press Enter or \"Measure\" during acquisition.", colourMuted)(gtx)
			}),
			layout.Flexed(1, func(gtx C) D {
				defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
				return material.List(application.theme, &widgets.resultsList).Layout(gtx, len(results),
					func(gtx C, position int) D {
						result := results[position]
						return row(gtx, []string{
							fmt.Sprint(result.Number), result.StartClock[11:], fmt.Sprintf("%g s", result.LengthSeconds),
							formatFemtoamps(result.MeanKept, 2), formatFemtoamps(result.SdKept, 2),
							formatFemtoamps(result.MeanProcessed, 2), formatFemtoamps(result.SdProcessed, 2),
							fmt.Sprintf("%d / %d / %d", result.Used, result.Rejected, result.Missing),
						}, application.cellColours(&result, low, high), widgets.resultRows[position])
					})
			}),
		)
	})
}

// layoutHeatmapControls: the Heatmap toggle and, while it is on, the scale
// end values and the CV flag threshold.
func (application *App) layoutHeatmapControls(gtx C) D {
	settings := &application.settings
	widgets := application.widgets
	if widgets.heatmap.Clicked(gtx) {
		settings.Heatmap = !settings.Heatmap
		application.settingsChanged()
	}
	children := []layout.FlexChild{}
	if settings.Heatmap {
		if low, high, found := heatRange(application.session.Timed); found {
			children = append(children,
				layout.Rigid(application.text(formatFemtoamps(low, 2), colourMuted)),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Left: unit.Dp(6), Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
						size := image.Pt(gtx.Dp(70), gtx.Dp(12))
						for x := 0; x < size.X; x++ {
							column := image.Rect(x, 0, x+1, size.Y)
							paint.FillShape(gtx.Ops, heatColour(float64(x)/float64(size.X-1)), clip.Rect(column).Op())
						}
						return D{Size: size}
					})
				}),
				layout.Rigid(application.text(formatFemtoamps(high, 2)+" fA", colourMuted)),
				layout.Rigid(layout.Spacer{Width: unit.Dp(16)}.Layout),
			)
		}
		children = append(children, layout.Rigid(func(gtx C) D {
			gtx.Constraints.Max.X = gtx.Dp(250)
			direction, dimensions := application.stepperRow(gtx, &widgets.cvFlag, "Flag CV >",
				fmt.Sprintf("%g %%", settings.CVFlagPercent))
			if direction != 0 {
				settings.CVFlagPercent = stepLadder(ladderCVFlagPercent, settings.CVFlagPercent, direction)
				application.settingsChanged()
			}
			return dimensions
		}), layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout))
	}
	children = append(children, layout.Rigid(func(gtx C) D {
		caption := "Heatmap"
		if settings.Heatmap {
			caption = "Heatmap off"
		}
		return application.smallButton(gtx, &widgets.heatmap, caption)
	}))
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

// updateNote saves a changed note when its field loses focus or one second
// after the last keystroke (Enter is handled in handleKeys).
func (application *App) updateNote(gtx C, index int, row *resultRow) {
	for {
		received, ok := row.note.Update(gtx)
		if !ok {
			break
		}
		if _, changed := received.(widget.ChangeEvent); changed {
			row.lastEdit = gtx.Now
		}
	}
	if row.note.Text() == application.session.Timed[index].Note {
		return
	}
	if !gtx.Focused(&row.note) || gtx.Now.Sub(row.lastEdit) >= noteSaveDelay {
		application.session.SetNote(index, row.note.Text())
		return
	}
	gtx.Execute(op.InvalidateCmd{At: row.lastEdit.Add(noteSaveDelay)})
}

// layoutPanel is the right side: tabs on top switch between Acquisition
// (Start / Stop, timed average, user flag), Filter Setup (alignment,
// rejection, filters) and Data Processing (the Processed trace and event
// and shape detection, the detector config); each tab scrolls on its own.
// In training mode the column shows the Train events, Event detection,
// Shape detection and Detector config cards instead, without tabs.
func (application *App) layoutPanel(gtx C) D {
	widgets := application.widgets
	if widgets.filterTab.Clicked(gtx) {
		widgets.panelTab = panelTabFilters
	}
	if widgets.acquisitionTab.Clicked(gtx) {
		widgets.panelTab = panelTabAcquisition
	}
	if widgets.processingTab.Clicked(gtx) {
		widgets.panelTab = panelTabProcessing
	}
	if widgets.heaterTab.Clicked(gtx) {
		widgets.panelTab = panelTabHeater
	}
	if widgets.boardTab.Clicked(gtx) {
		widgets.panelTab = panelTabBoard
	}
	heaterTab := widgets.panelTab == panelTabHeater || widgets.panelTab == panelTabBoard
	if heaterTab && !application.heaterTabsShown() {
		widgets.panelTab = panelTabAcquisition
	}
	width := gtx.Dp(unit.Dp(application.panelWidth()))
	gtx.Constraints.Min.X, gtx.Constraints.Max.X = width, width
	if widgets.panelTab == panelTabHeater {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(application.layoutPanelTabs),
			layout.Flexed(1, application.layoutHeaterTab),
		)
	}
	list := &widgets.acquisitionList
	if application.training {
		trainingSections := []layout.Widget{application.layoutTraining, application.layoutEventDetection,
			application.layoutShapeDetection, application.layoutDetectorConfig}
		return material.List(application.theme, &widgets.trainingList).Layout(gtx, len(trainingSections),
			func(gtx C, index int) D {
				return trainingSections[index](gtx)
			})
	}
	sections := []layout.Widget{
		application.layoutAcquisition,
		application.layoutTimedControls,
		application.layoutUserFlag,
	}
	if widgets.panelTab == panelTabFilters {
		list = &widgets.filterList
		sections = []layout.Widget{
			application.layoutAlignment,
			application.layoutRejection,
			application.layoutStages,
		}
	}
	if widgets.panelTab == panelTabProcessing {
		list = &widgets.processingList
		sections = []layout.Widget{application.layoutProcessedTrace, application.layoutEventDetection,
			application.layoutShapeDetection, application.layoutDetectorConfig}
	}
	if widgets.panelTab == panelTabBoard {
		list = &widgets.filterList
		sections = []layout.Widget{application.layoutBoardSettings}
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(application.layoutPanelTabs),
		layout.Flexed(1, func(gtx C) D {
			return material.List(application.theme, list).Layout(gtx, len(sections),
				func(gtx C, index int) D { return sections[index](gtx) })
		}),
	)
}

// layoutPanelTabs: the tabs (five with the heater firmware) side by side as
// labels over a thin grey line; the open tab in bold blue with a thick blue
// underline, the others in grey, darker under the pointer.
func (application *App) layoutPanelTabs(gtx C) D {
	widgets := application.widgets
	tab := func(button *widget.Clickable, value, caption string) layout.FlexChild {
		return layout.Flexed(1, func(gtx C) D {
			active := widgets.panelTab == value
			return button.Layout(gtx, func(gtx C) D {
				pointer.CursorPointer.Add(gtx.Ops)
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						label := material.Body1(application.theme, caption)
						label.Alignment = text.Middle
						label.Color = colourMuted
						if button.Hovered() {
							label.Color = colourAxisText
						}
						if active {
							label.Color, label.Font.Weight = colourProcessed, 600
						}
						inset := layout.Inset{Top: unit.Dp(10), Bottom: unit.Dp(8)}
						return inset.Layout(gtx, label.Layout)
					}),
					layout.Rigid(func(gtx C) D { return application.tabUnderline(gtx, active) }),
				)
			})
		})
	}
	// With the heater's two tabs as well, the processing tab's caption is
	// shortened so that five tabs fit the column.
	processing := "Data Processing"
	if application.heaterTabsShown() {
		processing = "Processing"
	}
	tabs := []layout.FlexChild{
		tab(&widgets.acquisitionTab, panelTabAcquisition, "Acquisition"),
		tab(&widgets.filterTab, panelTabFilters, "Filter Setup"),
		tab(&widgets.processingTab, panelTabProcessing, processing),
	}
	if application.heaterTabsShown() {
		tabs = append(tabs, tab(&widgets.heaterTab, panelTabHeater, "Heater"),
			tab(&widgets.boardTab, panelTabBoard, "Settings"))
	}
	return layout.Inset{Left: unit.Dp(6), Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{}.Layout(gtx, tabs...)
	})
}

// tabUnderline is the strip under a tab, 3 dp tall: filled blue for the open
// tab, a 1 dp grey line along its bottom for the other.
func (application *App) tabUnderline(gtx C, active bool) D {
	size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(3))
	line := image.Rectangle{Min: image.Pt(0, size.Y-gtx.Dp(1)), Max: size}
	colour := colourBorder
	if active {
		line.Min.Y, colour = 0, colourProcessed
	}
	paint.FillShape(gtx.Ops, colour, clip.Rect(line).Op())
	return D{Size: size}
}

// layoutAcquisition: the Acquisition card with Start / Stop acquisition,
// green to start, amber to stop, disabled with no sensor; during a cycle it
// aborts the cycle. With the heater firmware, Calibrate system / Start Cycle
// below it, then the Pump, Red LED and Blue LED buttons and the LED cycle.
func (application *App) layoutAcquisition(gtx C) D {
	widgets := application.widgets
	if widgets.startStop.Clicked(gtx) {
		application.toggleSession()
	}
	recording := application.recording()
	return application.card(gtx, "Acquisition", func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		caption := "Start acquisition"
		switch {
		case application.cycleActive:
			caption = "Abort cycle"
		case recording:
			caption = "Stop acquisition"
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				button := material.Button(application.theme, &widgets.startStop, caption)
				button.Background = colourGood
				if recording {
					button.Background = colourWarning
				}
				if !recording && (!application.connected || application.pendingCycle != "") {
					gtx = gtx.Disabled()
				}
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return button.Layout(gtx)
			}),
			layout.Rigid(func(gtx C) D {
				if application.cycleActive {
					return D{}
				}
				return application.cycleSlotButton(gtx, &widgets.cycleSlot)
			}),
			layout.Rigid(func(gtx C) D {
				if !application.heaterTabsShown() {
					return D{}
				}
				return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, application.layoutOutputButtons)
			}),
			layout.Rigid(func(gtx C) D {
				if !application.heaterTabsShown() {
					return D{}
				}
				return application.layoutLEDCycle(gtx)
			}),
		)
	})
}

// layoutTimedControls: manual or auto mode, length, the automatic
// acquisition settings in auto mode, Measure / Start auto / Cancel and
// progress.
func (application *App) layoutTimedControls(gtx C) D {
	settings := &application.settings
	widgets := application.widgets
	session := &application.session
	if widgets.timedStart.Clicked(gtx) {
		application.startTimed()
	}
	if widgets.timedCancel.Clicked(gtx) {
		application.cancelTimed()
	}
	if widgets.autoMode.Update(gtx) {
		settings.AutoMode = widgets.autoMode.Value == timedModeAuto
		application.settingsChanged()
	}
	running := session.Pending != nil || application.auto != nil
	startCaption := "Measure (Enter)"
	if settings.AutoMode {
		startCaption = "Start auto (Enter)"
	}
	return application.card(gtx, "Timed average", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(material.RadioButton(application.theme, &widgets.autoMode, timedModeManual,
						"Manual").Layout),
					layout.Rigid(material.RadioButton(application.theme, &widgets.autoMode, timedModeAuto,
						"Automatic acquisition").Layout),
				)
			}),
			layout.Rigid(func(gtx C) D {
				direction, dimensions := application.stepperRow(gtx, &widgets.timedLength, "Length",
					fmt.Sprintf("%g s", settings.TimedSeconds))
				if direction != 0 {
					settings.TimedSeconds = stepLadder(ladderTimedSeconds, settings.TimedSeconds, direction)
					application.settingsChanged()
				}
				return dimensions
			}),
			layout.Rigid(func(gtx C) D {
				direction, dimensions := application.stepperRow(gtx, &widgets.stabilityK, "Stable if drift <",
					fmt.Sprintf("%g × noise sd", settings.StabilityK))
				if direction != 0 {
					settings.StabilityK = stepLadder(ladderStabilityK, settings.StabilityK, direction)
					application.settingsChanged()
				}
				return dimensions
			}),
			layout.Rigid(func(gtx C) D {
				if !settings.AutoMode {
					return D{}
				}
				return application.layoutAutoSettings(gtx)
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							if !session.Active || running {
								gtx = gtx.Disabled()
							}
							return material.Button(application.theme, &widgets.timedStart, startCaption).Layout(gtx)
						}),
						layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
						layout.Rigid(func(gtx C) D {
							if !running {
								return D{}
							}
							return application.smallButton(gtx, &widgets.timedCancel, "Cancel")
						}),
					)
				})
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, application.text(application.timedStatus(), colourMuted))
			}),
		)
	})
}

// layoutUserFlag: a text field and a button that mark an event in the raw
// file and on the graph; active only while recording. The text is kept
// for the next flag.
func (application *App) layoutUserFlag(gtx C) D {
	widgets := application.widgets
	if widgets.flagButton.Clicked(gtx) {
		application.placeFlag()
	}
	return application.card(gtx, "User Flag", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						return application.borderedEditor(gtx, &widgets.flagText, "event description")
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
					layout.Rigid(func(gtx C) D {
						if !application.recording() {
							gtx = gtx.Disabled()
						}
						return material.Button(application.theme, &widgets.flagButton, "User Flag (Space)").Layout(gtx)
					}),
				)
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, application.text(application.flagStatus(), colourMuted))
			}),
		)
	})
}

// flagStatus describes where flags go, or the latest flag.
func (application *App) flagStatus() string {
	if !application.recording() {
		return "Flags are saved only while recording."
	}
	flags := application.session.Flags
	if len(flags) == 0 {
		return "Saved in the raw file's flag column with the ADC temperature, at the first sample after its reading."
	}
	latest := flags[len(flags)-1]
	return fmt.Sprintf("Flags: %d · latest at %.2f s: %s", len(flags), float64(latest.Index)/samplesPerSecond, latest.Text)
}

// layoutAutoSettings: the automatic acquisition's settle time, number of
// reads and break between reads (each read lasts the timed Length).
func (application *App) layoutAutoSettings(gtx C) D {
	settings := &application.settings
	widgets := application.widgets
	rows := []struct {
		control *stepper
		label   string
		value   string
		ladder  []float64
		field   *float64
	}{
		{&widgets.autoSettle, "Stable for", fmt.Sprintf("%g s", settings.AutoSettleSeconds), ladderDelaySeconds,
			&settings.AutoSettleSeconds},
		{&widgets.autoBreak, "Break between reads", fmt.Sprintf("%g s", settings.AutoBreakSeconds), ladderDelaySeconds,
			&settings.AutoBreakSeconds},
	}
	children := []layout.FlexChild{layout.Rigid(func(gtx C) D {
		direction, dimensions := application.stepperRow(gtx, &widgets.autoReads, "Reads",
			fmt.Sprintf("%d × %g s", settings.AutoReads, settings.TimedSeconds))
		if direction != 0 {
			settings.AutoReads = int(stepLadder(ladderReadCount, float64(settings.AutoReads), direction))
			application.settingsChanged()
		}
		return dimensions
	})}
	for _, row := range rows {
		children = append(children, layout.Rigid(func(gtx C) D {
			direction, dimensions := application.stepperRow(gtx, row.control, row.label, row.value)
			if direction != 0 {
				*row.field = stepLadder(row.ladder, *row.field, direction)
				application.settingsChanged()
			}
			return dimensions
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// timedStatus describes the running automatic acquisition and timed
// average, or where results go.
func (application *App) timedStatus() string {
	session := &application.session
	if application.auto != nil {
		status := application.auto.Status(session)
		if session.Pending != nil {
			status += " · " + application.pendingStatus()
		}
		return status
	}
	if session.Pending != nil {
		return application.pendingStatus()
	}
	if session.TimedName != "" {
		return "Saved to " + session.TimedName
	}
	return "Saved to a timed_... file from the first result. Mean kept = raw after rejection; " +
		"mean filtered = after the whole chain."
}

// pendingStatus describes the running timed average's progress.
func (application *App) pendingStatus() string {
	session := &application.session
	pending := session.Pending
	received := len(session.Raw) - pending.StartIndex
	total := pending.EndIndex - pending.StartIndex
	if received < total {
		return fmt.Sprintf("#%d measuring %.1f / %g s", pending.Number, float64(received)/samplesPerSecond,
			pending.LengthSeconds)
	}
	waiting := pending.EndIndex - application.processor.ProvisionalFrom(application.settings.Processing)
	return fmt.Sprintf("#%d settling: filters need %.1f s more data", pending.Number,
		float64(waiting)/samplesPerSecond)
}

// layoutAlignment: centred or causal filters.
func (application *App) layoutAlignment(gtx C) D {
	widgets := application.widgets
	if widgets.alignment.Update(gtx) {
		application.settings.Processing.Alignment = Alignment(widgets.alignment.Value)
		application.settingsChanged()
	}
	_, forward := application.settings.Processing.reach()
	note := fmt.Sprintf("Newest %.1f s is provisional (grey band).", float64(forward)/samplesPerSecond)
	if application.settings.Processing.Alignment == AlignCausal {
		note = "Outputs use past samples only: final at once, lag behind steps."
	}
	return application.card(gtx, "Filter alignment", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(material.RadioButton(application.theme, &widgets.alignment, string(AlignCentred),
						"Centred (zero lag)").Layout),
					layout.Rigid(material.RadioButton(application.theme, &widgets.alignment, string(AlignCausal),
						"Causal (realtime)").Layout),
				)
			}),
			layout.Rigid(application.text(note, colourMuted)),
		)
	})
}

// derivedNotes explain each Processed trace kind under its settings.
var derivedNotes = map[DerivedKind]string{
	DerivedRate:          "Slope of the signal by the chosen method.",
	DerivedSecond:        "Slope of the slope: the chosen method applied twice.",
	DerivedPercentChange: "100 × (x − x one lag earlier) / that earlier x; blank where it is ≤ 0.",
	DerivedLogDifference: "ln(x / x one lag earlier); blank where either is ≤ 0.",
	DerivedPercentStart:  "100 × (x − x₀) / x₀, x₀ the mean of the session's first window; blank when x₀ ≤ 0.",
	DerivedRollingSd:     "Standard deviation over the window: how the noise changes during the run.",
	DerivedZScore:        "(x − window mean) / window SD: changes as multiples of the current noise.",
	DerivedIntegral:      "Running area from the start: fC for the light detector, edges for the S9705.",
}

// slopeMethodNotes explain the slope methods of the derivatives.
var slopeMethodNotes = map[RateMethod]string{
	RateDifference: "Difference of neighbouring samples: no lag, but carries the full sample noise.",
	RateTrailing:   "Least-squares slope over the window ending at each sample: final at once, lags by half the window.",
	RateCentred:    "Least-squares slope over the window centred on each sample: no lag; the newest half window is provisional.",
}

// layoutProcessedTrace: what the Processed traces show (kind selector), and
// for that kind its slope method or window alignment, window (or lag) and
// time unit, with notes on the kind and method.
func (application *App) layoutProcessedTrace(gtx C) D {
	widgets := application.widgets
	derived := &application.settings.Derived
	if widgets.derivedKind.Update(gtx) {
		derived.Kind = DerivedKind(widgets.derivedKind.Value)
		if derived.isRolling() && derived.Method == RateDifference {
			derived.Method, widgets.derivedMethod.Value = RateTrailing, string(RateTrailing)
		}
		application.settingsChanged()
	}
	if widgets.derivedMethod.Update(gtx) {
		derived.Method = RateMethod(widgets.derivedMethod.Value)
		application.settingsChanged()
	}
	if widgets.derivedUnit.Update(gtx) {
		derived.Unit = RateUnit(widgets.derivedUnit.Value)
		application.settingsChanged()
	}
	radio := func(group *widget.Enum, key, caption string) layout.FlexChild {
		return layout.Flexed(1, material.RadioButton(application.theme, group, key, caption).Layout)
	}

	// Kind selector, two per row
	children := []layout.FlexChild{}
	for index := 0; index < len(derivedKinds); index += 2 {
		pair := derivedKinds[index:min(index+2, len(derivedKinds))]
		children = append(children, layout.Rigid(func(gtx C) D {
			cells := []layout.FlexChild{}
			for _, option := range pair {
				cells = append(cells, radio(&widgets.derivedKind, string(option.kind), option.caption))
			}
			return layout.Flex{}.Layout(gtx, cells...)
		}))
	}
	notes := []string{derivedNotes[derived.Kind]}

	// Slope method for the derivatives, window alignment for the rolling statistics
	if derived.isDerivative() {
		notes = append(notes, slopeMethodNotes[derived.Method])
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Flex{}.Layout(gtx, radio(&widgets.derivedMethod, string(RateDifference), "Difference"),
				radio(&widgets.derivedMethod, string(RateTrailing), "Trailing slope"),
				radio(&widgets.derivedMethod, string(RateCentred), "Centred slope"))
		}))
	}
	if derived.isRolling() {
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Flex{}.Layout(gtx, radio(&widgets.derivedMethod, string(RateTrailing), "Trailing window"),
				radio(&widgets.derivedMethod, string(RateCentred), "Centred window"))
		}))
	}

	// Window, named for what it is to the kind
	if derived.usesWindow() {
		label := "Window"
		switch derived.Kind {
		case DerivedPercentChange, DerivedLogDifference:
			label = "Lag"
		case DerivedPercentStart:
			label = "Start window"
		}
		alignment := AlignCausal
		if derived.Method == RateCentred && (derived.isDerivative() || derived.isRolling()) {
			alignment = AlignCentred
		}
		children = append(children, layout.Rigid(func(gtx C) D {
			direction, dimensions := application.stepperRow(gtx, &widgets.derivedWindow, label,
				formatWindow(derived.WindowSeconds, alignment))
			if direction != 0 {
				derived.WindowSeconds = stepLadder(ladderWindowSeconds, derived.WindowSeconds, direction)
				application.settingsChanged()
			}
			return dimensions
		}))
	}
	if derived.isDerivative() {
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(application.text("Unit", colourMuted)),
				layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
				radio(&widgets.derivedUnit, string(RatePerSecond), "per second"),
				radio(&widgets.derivedUnit, string(RatePerMinute), "per minute"),
			)
		}))
	}
	for _, note := range notes {
		children = append(children, layout.Rigid(application.text(note, colourMuted)))
	}
	children = append(children, layout.Rigid(application.text("Light detector: from the filtered signal. "+
		"S9705: from its gated Hz. Show either as Processed under Traces.", colourMuted)))
	return application.card(gtx, "Processed trace", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// layoutRejection: rejection mode, its parameters and how much it rejects.
func (application *App) layoutRejection(gtx C) D {
	widgets := application.widgets
	rejection := &application.settings.Processing.Rejection
	alignment := application.settings.Processing.Alignment
	if widgets.rejectionMode.Update(gtx) {
		rejection.Mode = RejectionMode(widgets.rejectionMode.Value)
		application.settingsChanged()
	}
	rejectedCount, receivedCount := 0, 0
	for index, flag := range application.processor.result.rejected {
		if flag {
			rejectedCount++
		}
		if !math.IsNaN(application.session.Raw[index]) {
			receivedCount++
		}
	}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(material.RadioButton(application.theme, &widgets.rejectionMode, string(RejectOff), "Off").Layout),
				layout.Rigid(material.RadioButton(application.theme, &widgets.rejectionMode, string(RejectNoise),
					"k × noise sd").Layout),
				layout.Rigid(material.RadioButton(application.theme, &widgets.rejectionMode, string(RejectLevel),
					"k × baseline").Layout),
			)
		}),
	}
	if rejection.Mode != RejectOff {
		children = append(children, layout.Rigid(func(gtx C) D {
			direction, dimensions := application.stepperRow(gtx, &widgets.baselineWindow, "Baseline median",
				formatWindow(rejection.BaselineSeconds, alignment))
			if direction != 0 {
				rejection.BaselineSeconds = stepLadder(ladderWindowSeconds, rejection.BaselineSeconds, direction)
				application.settingsChanged()
			}
			return dimensions
		}))
	}
	if rejection.Mode == RejectNoise {
		children = append(children,
			layout.Rigid(func(gtx C) D {
				direction, dimensions := application.stepperRow(gtx, &widgets.noiseWindow, "Noise sd window",
					formatWindow(rejection.NoiseSeconds, alignment))
				if direction != 0 {
					rejection.NoiseSeconds = stepLadder(ladderNoiseSeconds, rejection.NoiseSeconds, direction)
					application.settingsChanged()
				}
				return dimensions
			}),
			layout.Rigid(func(gtx C) D {
				direction, dimensions := application.stepperRow(gtx, &widgets.noiseK, "Reject beyond",
					fmt.Sprintf("%g × sd", rejection.NoiseK))
				if direction != 0 {
					rejection.NoiseK = stepLadder(ladderNoiseK, rejection.NoiseK, direction)
					application.settingsChanged()
				}
				return dimensions
			}),
			layout.Rigid(application.text("Rejects |x − baseline| > k × robust noise sd (1.4826 × median |x − baseline|).",
				colourMuted)),
		)
	}
	if rejection.Mode == RejectLevel {
		children = append(children,
			layout.Rigid(func(gtx C) D {
				direction, dimensions := application.stepperRow(gtx, &widgets.levelK, "k", fmt.Sprintf("%g", rejection.LevelK))
				if direction != 0 {
					rejection.LevelK = stepLadder(ladderLevelK, rejection.LevelK, direction)
					application.settingsChanged()
				}
				return dimensions
			}),
			layout.Rigid(application.text(fmt.Sprintf("Rejects |x − baseline| > %.0f %% of |baseline|.",
				(rejection.LevelK-1)*100), colourMuted)),
		)
	}
	if rejection.Mode != RejectOff && receivedCount > 0 {
		share := float64(rejectedCount) / float64(receivedCount)
		summary := fmt.Sprintf("Rejected %d of %d samples (%.2f %%)", rejectedCount, receivedCount, share*100)
		colour := colourMuted
		if share > 0.5 {
			colour = colourWarning
			summary += ". Most samples rejected: the baseline may be near zero for the level rule."
		}
		children = append(children, layout.Rigid(application.text(summary, colour)))
	}
	return application.card(gtx, "Rejection (before filters)", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// layoutStages: the ordered filter chain and the buttons that add stages.
func (application *App) layoutStages(gtx C) D {
	processing := &application.settings.Processing
	widgets := application.widgets
	for len(widgets.stageRows) < len(processing.Stages) {
		row := new(stageRow)
		row.enabled.Value = processing.Stages[len(widgets.stageRows)].Enabled
		widgets.stageRows = append(widgets.stageRows, row)
	}
	application.handleStageButtons(gtx)

	children := []layout.FlexChild{}
	for index := range processing.Stages {
		children = append(children, layout.Rigid(func(gtx C) D { return application.layoutStage(gtx, index) }))
	}
	if len(processing.Stages) == 0 {
		children = append(children, layout.Rigid(application.text("No filters: the filtered trace is the kept raw signal.",
			colourMuted)))
	}
	children = append(children, layout.Rigid(func(gtx C) D {
		return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
			rows := []layout.FlexChild{}
			for start := 0; start < len(stageKindsInOrder); start += 3 {
				kinds := stageKindsInOrder[start:min(start+3, len(stageKindsInOrder))]
				rows = append(rows, layout.Rigid(func(gtx C) D {
					buttons := []layout.FlexChild{}
					for _, kind := range kinds {
						buttons = append(buttons, layout.Rigid(func(gtx C) D {
							return layout.Inset{Right: unit.Dp(6), Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
								return application.smallButton(gtx, widgets.addStage[kind], "+ "+shortStageName(kind))
							})
						}))
					}
					return layout.Flex{}.Layout(gtx, buttons...)
				}))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
		})
	}))
	return application.card(gtx, "Filter chain (in order)", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// shortStageName is the label of an "add stage" button.
func shortStageName(kind StageKind) string {
	switch kind {
	case StageExponential:
		return "EMA"
	case StageButterworth:
		return "Butterworth"
	case StageSavGol:
		return "Savitzky-Golay"
	case StageBlock:
		return "Block avg"
	case StageMedian:
		return "Median"
	}
	return "Moving avg"
}

// handleStageButtons applies add, move, remove and enable clicks.
func (application *App) handleStageButtons(gtx C) {
	processing := &application.settings.Processing
	widgets := application.widgets
	for _, kind := range stageKindsInOrder {
		if widgets.addStage[kind].Clicked(gtx) {
			processing.Stages = append(processing.Stages, defaultStage(kind))
			row := new(stageRow)
			row.enabled.Value = true
			widgets.stageRows = append(widgets.stageRows, row)
			application.settingsChanged()
		}
	}
	for index := 0; index < len(processing.Stages); index++ {
		row := widgets.stageRows[index]
		switch {
		case row.enabled.Update(gtx):
			processing.Stages[index].Enabled = row.enabled.Value
		case row.up.Clicked(gtx) && index > 0:
			application.swapStages(index, index-1)
		case row.down.Clicked(gtx) && index < len(processing.Stages)-1:
			application.swapStages(index, index+1)
		case row.remove.Clicked(gtx):
			processing.Stages = append(processing.Stages[:index], processing.Stages[index+1:]...)
			widgets.stageRows = append(widgets.stageRows[:index], widgets.stageRows[index+1:]...)
		default:
			continue
		}
		application.settingsChanged()
	}
}

// swapStages swaps two stages together with their controls.
func (application *App) swapStages(first, second int) {
	stages := application.settings.Processing.Stages
	rows := application.widgets.stageRows
	stages[first], stages[second] = stages[second], stages[first]
	rows[first], rows[second] = rows[second], rows[first]
}

// layoutStage draws one stage: enable box, move / remove buttons and its
// parameters.
func (application *App) layoutStage(gtx C, index int) D {
	processing := &application.settings.Processing
	stage := &processing.Stages[index]
	row := application.widgets.stageRows[index]

	// Parameters per kind: label, shown value, ladder and the field it steps
	type parameter struct {
		control *stepper
		label   string
		value   string
		ladder  []float64
		field   *float64
		integer *int
	}
	var parameters []parameter
	switch stage.Kind {
	case StageMean, StageMedian:
		parameters = []parameter{{&row.first, "Window", formatWindow(stage.Seconds, processing.Alignment),
			ladderWindowSeconds, &stage.Seconds, nil}}
	case StageExponential:
		parameters = []parameter{{&row.first, "Time constant", fmt.Sprintf("%g s", stage.Seconds), ladderTauSeconds,
			&stage.Seconds, nil}}
	case StageBlock:
		parameters = []parameter{{&row.first, "Block", fmt.Sprintf("%g s", stage.Seconds), ladderBlockSeconds,
			&stage.Seconds, nil}}
	case StageButterworth:
		parameters = []parameter{
			{&row.first, "Cutoff", fmt.Sprintf("%g Hz", stage.CutoffHz), ladderCutoffHz, &stage.CutoffHz, nil},
			{&row.second, "Order", fmt.Sprint(stage.Order), ladderButterOrder, nil, &stage.Order},
		}
	case StageSavGol:
		parameters = []parameter{
			{&row.first, "Window", formatWindow(stage.Seconds, processing.Alignment), ladderSavGolSeconds,
				&stage.Seconds, nil},
			{&row.second, "Polynomial order", fmt.Sprint(stage.PolyOrder), ladderPolyOrder, nil, &stage.PolyOrder},
		}
	}

	children := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return application.text(fmt.Sprintf("%d.", index+1), colourMuted)(gtx)
				}),
				layout.Flexed(1, material.CheckBox(application.theme, &row.enabled, stageNames[stage.Kind]).Layout),
				layout.Rigid(func(gtx C) D { return application.smallButton(gtx, &row.up, "↑") }),
				layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
				layout.Rigid(func(gtx C) D { return application.smallButton(gtx, &row.down, "↓") }),
				layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
				layout.Rigid(func(gtx C) D { return application.smallButton(gtx, &row.remove, "✕") }),
			)
		}),
	}
	for _, item := range parameters {
		children = append(children, layout.Rigid(func(gtx C) D {
			direction, dimensions := application.stepperRow(gtx, item.control, item.label, item.value)
			if direction == 0 {
				return dimensions
			}
			if item.field != nil {
				*item.field = stepLadder(item.ladder, *item.field, direction)
			} else {
				*item.integer = int(stepLadder(item.ladder, float64(*item.integer), direction))
			}
			application.settingsChanged()
			return dimensions
		}))
	}
	if stage.Kind == StageSavGol && stage.PolyOrder >= secondsToSamples(stage.Seconds) {
		children = append(children, layout.Rigid(application.text("Order is lowered to fit the window.",
			colourWarning)))
	}
	return layout.Inset{Bottom: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// settingsChanged marks the settings for saving after this frame.
func (application *App) settingsChanged() {
	application.dirty = true
}

// colourScrim dims the window behind the test-name dialog.
var colourScrim = color.NRGBA{R: 20, G: 24, B: 32, A: 110}

// layoutPeriodicTemp: the test-name dialog's periodic ADC temperature
// option, a tickbox with its interval stepper (greyed while off) and what
// each reading costs.
func (application *App) layoutPeriodicTemp(gtx C) D {
	widgets := application.widgets
	settings := &application.settings
	return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(material.CheckBox(application.theme, &widgets.dialogTemp,
				"Sample the ADC temperature periodically").Layout),
			layout.Rigid(func(gtx C) D {
				if !settings.PeriodicTemp {
					gtx = gtx.Disabled()
				}
				direction, dimensions := application.stepperRow(gtx, &widgets.tempInterval, "Every",
					formatSpan(settings.PeriodicTempSeconds))
				if direction != 0 {
					settings.PeriodicTempSeconds = stepLadder(ladderTempInterval, settings.PeriodicTempSeconds, direction)
					application.settingsChanged()
				}
				return dimensions
			}),
			layout.Rigid(application.text("Each reading goes in the raw file's adc_temp_C column and on the graph; "+
				"the light detector misses about 100 ms (a G gap).", colourMuted)),
		)
	})
}

// layoutNameDialog draws the test-name dialog over the dimmed window while it
// is open. The dim layer takes every pointer event, so nothing behind it
// reacts. The dialog shows the file name the typed name gives; Start needs a
// usable name. Ticking automatic acquisition runs the timed-average auto
// settings as soon as the file is created, then stops the acquisition.
func (application *App) layoutNameDialog(gtx C) {
	widgets := application.widgets
	settings := application.settings
	if widgets.dialogStart.Clicked(gtx) {
		application.confirmNameDialog()
	}
	if widgets.dialogCancel.Clicked(gtx) {
		widgets.dialogOpen = false
	}
	if widgets.dialogTemp.Update(gtx) {
		application.settings.PeriodicTemp = widgets.dialogTemp.Value
		application.settingsChanged()
	}
	if !widgets.dialogOpen {
		return
	}
	if widgets.dialogFocus {
		widgets.dialogFocus = false
		gtx.Execute(key.FocusCmd{Tag: &widgets.testName})
	}

	// Dim layer that swallows pointer events
	area := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
	event.Op(gtx.Ops, &widgets.dialogScrim)
	for {
		_, ok := gtx.Event(pointer.Filter{
			Target:  &widgets.dialogScrim,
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

	// Texts: purpose, resulting file name and the automatic acquisition settings
	testName := sanitiseTestName(widgets.testName.Text())
	title := "Start acquisition"
	startCaption := "Start (Enter)"
	if widgets.dialogCycle {
		title, startCaption = "Start cycle", "Start cycle (Enter)"
	}
	preview := "Type a test name: letters, digits, - _ . (other characters become _)."
	if testName != "" {
		stamp := time.Now().Format("20060102_150405") + "_" + testName
		preview = fmt.Sprintf("Files: raw_%s.csv and timed_%s.csv", stamp, stamp)
	}
	autoLabel := fmt.Sprintf("Automatic acquisition: once stable for %g s, then %d × %g s reads, %g s apart; "+
		"then stop and close the file", settings.AutoSettleSeconds, settings.AutoReads, settings.TimedSeconds,
		settings.AutoBreakSeconds)

	gtx.Constraints.Min = gtx.Constraints.Max
	layout.Center.Layout(gtx, func(gtx C) D {
		width := gtx.Dp(560)
		gtx.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, gtx.Constraints.Max.Y)}
		return application.card(gtx, title, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(application.text("Test name", colourMuted)),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
						return application.borderedEditor(gtx, &widgets.testName, "e.g. 0.25nM_series1")
					})
				}),
				layout.Rigid(application.text(preview, colourMuted)),
				layout.Rigid(func(gtx C) D {
					if widgets.dialogCycle {
						return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, application.text(
							"The heater starts and the recording runs until the hold completes; then the "+
								"stream stops, the files close and the heater goes idle.", colourMuted))
					}
					return layout.Inset{Top: unit.Dp(8)}.Layout(gtx,
						material.CheckBox(application.theme, &widgets.dialogAuto, autoLabel).Layout)
				}),
				layout.Rigid(func(gtx C) D {
					if widgets.dialogCycle {
						return D{}
					}
					return application.text("Auto settings are set in the Timed average panel.", colourMuted)(gtx)
				}),
				layout.Rigid(application.layoutPeriodicTemp),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 0)} }),
							layout.Rigid(func(gtx C) D {
								return material.Button(application.theme, &widgets.dialogCancel, "Cancel (Esc)").Layout(gtx)
							}),
							layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
							layout.Rigid(func(gtx C) D {
								if testName == "" {
									gtx = gtx.Disabled()
								}
								return material.Button(application.theme, &widgets.dialogStart, startCaption).Layout(gtx)
							}),
						)
					})
				}),
			)
		})
	})
}
