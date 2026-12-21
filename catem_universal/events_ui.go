package main

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// eventControls are the widgets of the Event detection card and of the
// training mode.
type eventControls struct {
	eventsEnabled, eventsLight, eventsS9705                     widget.Bool
	eventMinStep, eventPlateau, eventTransition, eventTolerance stepper
	trainToggle, trainAdd, trainDetect                          widget.Clickable
	trainSignal, trainType                                      widget.Enum
	trainNewType                                                widget.Editor
	trainDelete                                                 []widget.Clickable
	trainingList                                                widget.List
}

// initEventControls sets the event widgets from the saved settings.
func (widgets *eventControls) initEventControls(settings EventSettings) {
	widgets.eventsEnabled.Value = settings.Enabled
	widgets.eventsLight.Value = settings.Light
	widgets.eventsS9705.Value = settings.S9705
	widgets.trainSignal.Value = eventSignalLight
	widgets.trainNewType = widget.Editor{SingleLine: true, Submit: true}
	widgets.trainingList.Axis = layout.Vertical
}

// eventDetection is the live detectors of the session started at session.
type eventDetection struct {
	session      time.Time
	light, s9705 EventDetector
}

// trainingFitKey is what the fit of the selection depends on: its span, the
// signal, the signal's length, the filter chain and the S9705 gate.
type trainingFitKey struct {
	start, end, length int
	signal, processing string
	gate               int
}

// trainingFit is the cached fit of the selection, for key.
type trainingFit struct {
	key trainingFitKey
	fit SigmoidFit
}

// s9705Values is the S9705 Hz trace of the session over the set gate.
func (application *App) s9705Values() []float64 {
	session := &application.session
	gate := secondsToSamples(application.settings.S9705GateSec)
	return application.s9705Trace.update(session.S9705, gate, session.StartTime)
}

// eventSignalValues are a signal's values for detection, the first sample
// not final yet, the shift of its time (the S9705 trace trails its counts
// by half a gate) and its smallest noise sd: 0.01 fA for the light
// detector, half the S9705's Hz step of one edge per gate.
func (application *App) eventSignalValues(signal string) (values []float64, final int, shift, noiseFloor float64) {
	if signal == eventSignalS9705 {
		gate := secondsToSamples(application.settings.S9705GateSec)
		values = application.s9705Values()
		return values, len(values), -float64(gate) / 2, 0.5 / application.settings.S9705GateSec
	}
	values = application.processor.result.processed
	return values, application.processor.ProvisionalFrom(application.settings.Processing), 0, 0.01
}

// detectEvents runs detection's detectors over the new final samples of
// each signal turned on and names the events found with the model.
func (application *App) detectEvents(detection *eventDetection) []DetectedEvent {
	settings := application.settings.Events
	found := []DetectedEvent{}
	for _, signal := range []string{eventSignalLight, eventSignalS9705} {
		detector := &detection.light
		if signal == eventSignalS9705 {
			detector = &detection.s9705
		}
		if (signal == eventSignalLight && !settings.Light) || (signal == eventSignalS9705 && !settings.S9705) {
			continue
		}
		values, final, shift, noiseFloor := application.eventSignalValues(signal)
		for _, fit := range detector.Scan(values, final, detectorParametersFor(settings, noiseFloor)) {
			found = append(found, newDetectedEvent(signal, fit, shift, application.session.CycleStartBefore,
				application.eventModel, settings.MatchTolerance))
		}
	}
	return found
}

// stepEventDetection adds the events found since the last frame to the
// running session (and its raw file) while detection is on; a new session
// starts the detectors again.
func (application *App) stepEventDetection() {
	session := &application.session
	if !session.Active || !application.settings.Events.Enabled {
		return
	}
	detection := &application.eventDetection
	if !detection.session.Equal(session.StartTime) {
		*detection = eventDetection{session: session.StartTime}
	}
	for _, event := range application.detectEvents(detection) {
		session.AddEvent(event)
	}
}

// runDetectorOnTrace runs the sigmoid and shape detectors over the whole
// opened trace with the current settings and models; their events replace
// those shown, but the file is not changed.
func (application *App) runDetectorOnTrace() {
	detection := eventDetection{}
	application.session.Events = application.detectEvents(&detection)
	application.session.ShapeEvents = application.detectShapes(&shapeDetection{}, true)
	application.message = fmt.Sprintf("Detectors found %d events and %d shapes in this file (shown only; the "+
		"file is unchanged).", len(application.session.Events), len(application.session.ShapeEvents))
}

// layoutEventDetection: the Event detection card: on or off, the signals,
// the sensitivity steppers, and the events of the session and the model.
func (application *App) layoutEventDetection(gtx C) D {
	widgets := application.widgets
	settings := &application.settings.Events
	toggles := []struct {
		control *widget.Bool
		field   *bool
	}{{&widgets.eventsEnabled, &settings.Enabled}, {&widgets.eventsLight, &settings.Light},
		{&widgets.eventsS9705, &settings.S9705}}
	for _, toggle := range toggles {
		if toggle.control.Update(gtx) {
			*toggle.field = toggle.control.Value
			application.settingsChanged()
		}
	}
	steppers := []struct {
		control *stepper
		label   string
		value   string
		ladder  []float64
		field   *float64
	}{
		{&widgets.eventMinStep, "Smallest step", fmt.Sprintf("%g × noise sd", settings.MinStep), ladderEventStep,
			&settings.MinStep},
		{&widgets.eventPlateau, "New level stable for", fmt.Sprintf("%g s", settings.PlateauSeconds), ladderPlateau,
			&settings.PlateauSeconds},
		{&widgets.eventTransition, "Longest change", fmt.Sprintf("%g s", settings.MaxTransitionSeconds),
			ladderTransition, &settings.MaxTransitionSeconds},
		{&widgets.eventTolerance, "Match tolerance", fmt.Sprintf("%g × spread", settings.MatchTolerance),
			ladderMatchTol, &settings.MatchTolerance},
	}
	children := []layout.FlexChild{
		layout.Rigid(material.CheckBox(application.theme, &widgets.eventsEnabled, "Detect events while acquiring").Layout),
		layout.Rigid(func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(material.CheckBox(application.theme, &widgets.eventsLight, "Light detector").Layout),
				layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
				layout.Rigid(material.CheckBox(application.theme, &widgets.eventsS9705, "S9705").Layout),
			)
		}),
	}
	for _, row := range steppers {
		children = append(children, layout.Rigid(func(gtx C) D {
			direction, dimensions := application.stepperRow(gtx, row.control, row.label, row.value)
			if direction != 0 {
				*row.field = stepLadder(row.ladder, *row.field, direction)
				application.settingsChanged()
			}
			return dimensions
		}))
	}
	notes := []string{
		"An event is a step between two stable levels, fitted with a sigmoid: light detector from the filtered " +
			"signal, S9705 from its gated Hz. It is named after the nearest trained type, else unclassified, " +
			"and saved in the raw file as a # event line.",
		application.eventStatus(),
		fmt.Sprintf("Trained model: %d types, %d examples (event_models.json in the data folder).",
			application.eventModel.typeCount(), len(application.eventModel.Examples)),
	}
	for _, note := range notes {
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, application.text(note, colourMuted))
		}))
	}
	return application.card(gtx, "Event detection", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// eventStatus is how many events the session has, with the latest.
func (application *App) eventStatus() string {
	events := application.session.Events
	if len(events) == 0 {
		return "No events in this session."
	}
	latest := events[len(events)-1]
	return fmt.Sprintf("Events: %d · latest %s at %.1f s (%s)", len(events), latest.Type,
		float64(latest.Mid)/samplesPerSecond, eventSignalNames[latest.Signal])
}

// layoutTrainButton: "Train events" switches the training mode on,
// "End training" off; it cannot start while acquiring.
func (application *App) layoutTrainButton(gtx C) D {
	if application.widgets.trainToggle.Clicked(gtx) {
		application.toggleTraining()
	}
	caption := "Train events"
	if application.training {
		caption = "End training"
	}
	if application.session.Active && !application.training {
		gtx = gtx.Disabled()
	}
	button := material.Button(application.theme, &application.widgets.trainToggle, caption)
	return layout.Inset{Right: unit.Dp(12)}.Layout(gtx, button.Layout)
}

// toggleTraining switches the training mode, which lets Alt+drag select a
// span on the graph; leaving it drops the selection.
func (application *App) toggleTraining() {
	if !application.training && application.session.Active {
		return
	}
	application.training = !application.training
	graph := &application.graph
	graph.SelectEnabled, graph.HasSelection = application.training, false
}

// selectionFit is the sigmoid fitted over the selection in the training
// signal, shifted like a detected event, with the selection's samples; ok
// is false without a selection or a fit.
func (application *App) selectionFit() (fit SigmoidFit, start, end int, ok bool) {
	start, end, selected := application.graph.SelectedSamples(len(application.session.Raw))
	if !selected {
		return SigmoidFit{}, start, end, false
	}
	signal := application.widgets.trainSignal.Value
	values, _, shift, _ := application.eventSignalValues(signal)
	key := trainingFitKey{start: start, end: end, length: len(values), signal: signal,
		processing: application.processor.settingsKey, gate: secondsToSamples(application.settings.S9705GateSec)}
	if application.trainingFit.key != key {
		fit = fitSigmoid(values, start, end)
		fit.Mid += shift
		application.trainingFit = trainingFit{key: key, fit: fit}
	}
	return application.trainingFit.fit, start, end, application.trainingFit.fit.OK
}

// trainingTypeName is the type a new example gets: the typed new name, or
// else the chosen existing type; "" when neither.
func (application *App) trainingTypeName() string {
	widgets := application.widgets
	if name := strings.TrimSpace(widgets.trainNewType.Text()); name != "" {
		return name
	}
	if slices.Contains(application.trainingTypeNames(), widgets.trainType.Value) {
		return widgets.trainType.Value
	}
	return ""
}

// trainingTypeNames are the trained types of the training kind (sigmoid
// or shape) in the training signal.
func (application *App) trainingTypeNames() []string {
	signal := application.widgets.trainSignal.Value
	if application.widgets.trainKind.Value == trainKindShape {
		return application.shapeModel.typeNames(signal)
	}
	return application.eventModel.typeNames(signal)
}

// addTrainingExample adds the selection's fit as an example of the chosen
// type and saves the model.
func (application *App) addTrainingExample() {
	widgets := application.widgets
	fit, start, end, ok := application.selectionFit()
	name := application.trainingTypeName()
	if !ok || name == "" || name == eventUnclassified {
		return
	}
	session := &application.session
	source := session.RawName
	if session.OpenedPath != "" {
		source = filepath.Base(session.OpenedPath)
	}
	mid := int(fit.Mid)
	example := EventExample{Type: name, Signal: widgets.trainSignal.Value,
		Features: featuresOf(fit, session.CycleStartBefore(mid)), Source: source, Start: start, End: end,
		Added: time.Now()}
	application.eventModel.Examples = append(application.eventModel.Examples, example)
	application.saveEventModel(fmt.Sprintf("Added an example of %s.", name))
	widgets.trainNewType.SetText("")
	widgets.trainType.Value = name
}

// saveEventModel writes the model file and shows done, or why it failed.
func (application *App) saveEventModel(done string) {
	if err := saveEventModel(application.directory, application.eventModel); err != nil {
		application.message = "Cannot save the event model: " + err.Error()
		return
	}
	application.message = done
}

// deleteTrainingExample removes example index from the model and saves it.
func (application *App) deleteTrainingExample(index int) {
	examples := application.eventModel.Examples
	removed := examples[index]
	application.eventModel.Examples = slices.Delete(slices.Clone(examples), index, index+1)
	application.saveEventModel(fmt.Sprintf("Deleted an example of %s.", removed.Type))
}

// layoutTraining: the Training card. What to teach (a sigmoid event or a
// shape), the signal, the selection and its fit or shape, the type (an
// existing one or a new name), Add example, Run detector on this file, and
// every example of the kind with Delete, newest first.
func (application *App) layoutTraining(gtx C) D {
	widgets := application.widgets
	shapeKind := widgets.trainKind.Value == trainKindShape
	if widgets.trainAdd.Clicked(gtx) {
		if shapeKind {
			application.addShapeExample()
		} else {
			application.addTrainingExample()
		}
	}
	if widgets.trainDetect.Clicked(gtx) {
		application.runDetectorOnTrace()
	}
	examples := application.eventModel.Examples
	if len(widgets.trainDelete) < len(examples) {
		widgets.trainDelete = make([]widget.Clickable, len(examples))
	}
	for index := range examples {
		if widgets.trainDelete[index].Clicked(gtx) {
			application.deleteTrainingExample(index)
			break
		}
	}
	shapeExamples := application.shapeModel.Examples
	if len(widgets.shapeDelete) < len(shapeExamples) {
		widgets.shapeDelete = make([]widget.Clickable, len(shapeExamples))
	}
	for index := range shapeExamples {
		if widgets.shapeDelete[index].Clicked(gtx) {
			application.deleteShapeExample(index)
			break
		}
	}
	shapeExamples = application.shapeModel.Examples
	name := application.trainingTypeName()
	var fit SigmoidFit
	var fitted bool
	selectionText := ""
	if shapeKind {
		_, fitted = application.selectionShape(name)
		selectionText = application.shapeSelectionText(fitted)
	} else {
		fit, _, _, fitted = application.selectionFit()
		selectionText = application.selectionText(fit, fitted)
	}
	instructions := "Open a saved raw file with Open trace, then Alt+drag across one event on the graph, from " +
		"the level before it to the level after it."
	if shapeKind {
		instructions = "Open a saved raw file with Open trace, then Alt+drag across one whole shape on the graph, " +
			"from just before it starts to just after it ends."
	}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(material.RadioButton(application.theme, &widgets.trainKind, trainKindSigmoid,
					"Sigmoid event").Layout),
				layout.Rigid(material.RadioButton(application.theme, &widgets.trainKind, trainKindShape,
					"Shape").Layout),
			)
		}),
		layout.Rigid(application.text(instructions, colourMuted)),
		layout.Rigid(func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(material.RadioButton(application.theme, &widgets.trainSignal, eventSignalLight,
					eventSignalNames[eventSignalLight]).Layout),
				layout.Rigid(material.RadioButton(application.theme, &widgets.trainSignal, eventSignalS9705,
					eventSignalNames[eventSignalS9705]).Layout),
			)
		}),
		layout.Rigid(application.text(selectionText, colourMuted)),
	}
	if !shapeKind && fitted && fit.RSquared < minimumRSquared {
		children = append(children, layout.Rigid(application.text(fmt.Sprintf(
			"Poor fit (R² below %g): the detector would not accept this as an event.", minimumRSquared),
			colourWarning)))
	}

	// The type: existing ones of the signal as radio buttons, or a new name
	children = append(children, layout.Rigid(func(gtx C) D {
		return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, application.text("Event type", colourMuted))
	}))
	for _, typeName := range application.trainingTypeNames() {
		children = append(children, layout.Rigid(
			material.RadioButton(application.theme, &widgets.trainType, typeName, typeName).Layout))
	}
	children = append(children,
		layout.Rigid(func(gtx C) D {
			return application.borderedEditor(gtx, &widgets.trainNewType, "new type name")
		}),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						if !fitted || name == "" || name == eventUnclassified {
							gtx = gtx.Disabled()
						}
						return material.Button(application.theme, &widgets.trainAdd, "Add example").Layout(gtx)
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
					layout.Rigid(func(gtx C) D {
						if len(application.session.Raw) == 0 {
							gtx = gtx.Disabled()
						}
						return material.Button(application.theme, &widgets.trainDetect,
							"Run detector on this file").Layout(gtx)
					}),
				)
			})
		}),
	)
	lines, deletes := []string{}, widgets.trainDelete
	header := fmt.Sprintf("Examples (each type uses its newest %d): %d", eventExamplesKept, len(examples))
	for _, example := range examples {
		lines = append(lines, exampleText(example))
	}
	if shapeKind {
		lines, deletes = []string{}, widgets.shapeDelete
		header = fmt.Sprintf("Shape examples (each type uses its newest %d): %d", shapeExamplesKept,
			len(shapeExamples))
		for _, example := range shapeExamples {
			lines = append(lines, shapeExampleText(example))
		}
	}
	children = append(children, application.exampleRows(header, lines, deletes)...)
	return application.card(gtx, "Train events", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// exampleRows are the header and every example's line, newest (last)
// first, each with its Delete button from deletes.
func (application *App) exampleRows(header string, lines []string, deletes []widget.Clickable) []layout.FlexChild {
	rows := []layout.FlexChild{layout.Rigid(func(gtx C) D {
		return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, application.text(header, colourMuted))
	})}
	for index := len(lines) - 1; index >= 0; index-- {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(2), Bottom: unit.Dp(2)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, application.text(lines[index], colourAxisText)),
					layout.Rigid(func(gtx C) D {
						return application.smallButton(gtx, &deletes[index], "Delete")
					}),
				)
			})
		}))
	}
	return rows
}

// selectionText describes the selection and its fit.
func (application *App) selectionText(fit SigmoidFit, fitted bool) string {
	start, end, selected := application.graph.SelectedSamples(len(application.session.Raw))
	if !selected {
		return "No selection."
	}
	span := fmt.Sprintf("Selected %.1f – %.1f s.", float64(start)/samplesPerSecond, float64(end)/samplesPerSecond)
	if !fitted {
		return span + " No sigmoid fits it."
	}
	unitText := eventSignalUnits[application.widgets.trainSignal.Value]
	cycleStart := application.session.CycleStartBefore(int(fit.Mid))
	return fmt.Sprintf("%s From %.4g to %.4g %s · steepest %.3g %s/s · 10–90 %% in %.1f s · half-way %.1f s "+
		"after the cycle start · R² %.3f", span, fit.Low, fit.High, unitText, fit.RatePerSecond(), unitText,
		fit.WidthSeconds(), (fit.Mid-float64(cycleStart))/samplesPerSecond, fit.RSquared)
}

// exampleText is one example's line in the list: type, signal, rate, time
// from the cycle start and where it came from.
func exampleText(example EventExample) string {
	rate := float64(example.Features.Direction) * math.Exp(example.Features.LogRate)
	return fmt.Sprintf("%s · %s · %.3g %s/s · %.0f s · %s @ %.1f s", example.Type,
		eventSignalNames[example.Signal], rate, eventSignalUnits[example.Signal], example.Features.CycleSeconds,
		example.Source, float64(example.Start)/samplesPerSecond)
}
