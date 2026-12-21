package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"gioui.org/x/explorer"
)

// Training kinds: what Add example teaches, a sigmoid event or a shape.
const (
	trainKindSigmoid = "sigmoid"
	trainKindShape   = "shape"
)

// shapeControls are the widgets of the Shape detection and Detector config
// cards and the shape parts of the training mode.
type shapeControls struct {
	shapesEnabled, shapesLight, shapesS9705 widget.Bool
	shapeCorrelation, shapeStretch          stepper
	shapeDelete                             []widget.Clickable
	trainKind                               widget.Enum
	configExport, configImport              widget.Clickable
}

// initShapeControls sets the shape widgets from the saved settings.
func (widgets *shapeControls) initShapeControls(settings ShapeSettings) {
	widgets.trainKind.Value = trainKindSigmoid
	widgets.syncShapeToggles(settings)
}

// syncShapeToggles sets the shape tickboxes from settings.
func (widgets *shapeControls) syncShapeToggles(settings ShapeSettings) {
	widgets.shapesEnabled.Value = settings.Enabled
	widgets.shapesLight.Value = settings.Light
	widgets.shapesS9705.Value = settings.S9705
}

// shapeDetection is the live shape detectors of the session started at
// session.
type shapeDetection struct {
	session      time.Time
	light, s9705 ShapeDetector
}

// detectShapes runs detection's detectors over the new final samples of
// each signal turned on; flush also returns each detector's held candidate
// (for a whole trace, which gets no later samples).
func (application *App) detectShapes(detection *shapeDetection, flush bool) []ShapeEvent {
	settings := application.settings.Shapes
	found := []ShapeEvent{}
	for _, signal := range []string{eventSignalLight, eventSignalS9705} {
		detector := &detection.light
		if signal == eventSignalS9705 {
			detector = &detection.s9705
		}
		if (signal == eventSignalLight && !settings.Light) || (signal == eventSignalS9705 && !settings.S9705) {
			continue
		}
		shapes := application.shapeModel.prepare(signal, settings.MaxStretch)
		if len(shapes) == 0 {
			continue
		}
		values, final, shift, noiseFloor := application.eventSignalValues(signal)
		matches := detector.Scan(values, final, shapes, settings.MinCorrelation, shapeNoiseFloorSds*noiseFloor)
		if flush {
			matches = append(matches, detector.Flush()...)
		}
		for _, match := range matches {
			found = append(found, newShapeEvent(signal, match, shift))
		}
	}
	return found
}

// stepShapeDetection adds the shapes found since the last frame to the
// running session (and its raw file) while shape detection is on; a new
// session starts the detectors again.
func (application *App) stepShapeDetection() {
	session := &application.session
	if !session.Active || !application.settings.Shapes.Enabled {
		return
	}
	detection := &application.shapeDetection
	if !detection.session.Equal(session.StartTime) {
		*detection = shapeDetection{session: session.StartTime}
	}
	for _, event := range application.detectShapes(detection, false) {
		session.AddShapeEvent(event)
	}
}

// layoutShapeDetection: the Shape detection card: on or off, the signals,
// the correlation and stretch steppers, and the shapes of the session and
// the model.
func (application *App) layoutShapeDetection(gtx C) D {
	widgets := application.widgets
	settings := &application.settings.Shapes
	toggles := []struct {
		control *widget.Bool
		field   *bool
	}{{&widgets.shapesEnabled, &settings.Enabled}, {&widgets.shapesLight, &settings.Light},
		{&widgets.shapesS9705, &settings.S9705}}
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
		{&widgets.shapeCorrelation, "Smallest correlation", fmt.Sprintf("%g", settings.MinCorrelation),
			ladderCorrelation, &settings.MinCorrelation},
		{&widgets.shapeStretch, "Stretch in time up to", fmt.Sprintf("%g ×", settings.MaxStretch), ladderStretch,
			&settings.MaxStretch},
	}
	children := []layout.FlexChild{
		layout.Rigid(material.CheckBox(application.theme, &widgets.shapesEnabled, "Detect shapes while acquiring").Layout),
		layout.Rigid(func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(material.CheckBox(application.theme, &widgets.shapesLight, "Light detector").Layout),
				layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
				layout.Rigid(material.CheckBox(application.theme, &widgets.shapesS9705, "S9705").Layout),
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
		"A shape is any trained form in the signal, matched by correlation with its examples, so its size and " +
			"baseline do not matter. Separate from the sigmoid events; saved in the raw file as a # shape line.",
		application.shapeStatus(),
		fmt.Sprintf("Shape model: %d types, %d examples (%s in the data folder; each type uses its newest %d).",
			application.shapeModel.typeCount(), len(application.shapeModel.Examples), shapeModelFile,
			shapeExamplesKept),
	}
	for _, note := range notes {
		children = append(children, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, application.text(note, colourMuted))
		}))
	}
	return application.card(gtx, "Shape detection", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

// shapeStatus is how many shapes the session has, with the latest.
func (application *App) shapeStatus() string {
	shapes := application.session.ShapeEvents
	if len(shapes) == 0 {
		return "No shapes in this session."
	}
	latest := shapes[len(shapes)-1]
	return fmt.Sprintf("Shapes: %d · latest %s at %.1f s (%s, r %.2f)", len(shapes), latest.Type,
		float64(latest.Start)/samplesPerSecond, eventSignalNames[latest.Signal], latest.Score)
}

// selectionShape is the selection in the training signal as a shape
// example of type; ok is false without a selection or with too many gaps.
func (application *App) selectionShape(eventType string) (ShapeExample, bool) {
	start, end, selected := application.graph.SelectedSamples(len(application.session.Raw))
	if !selected {
		return ShapeExample{}, false
	}
	signal := application.widgets.trainSignal.Value
	values, _, _, _ := application.eventSignalValues(signal)
	return newShapeExample(eventType, signal, values, start, end, application.traceSource(), time.Now())
}

// traceSource is the shown trace's file name, for an example's source.
func (application *App) traceSource() string {
	session := &application.session
	if session.OpenedPath != "" {
		return filepath.Base(session.OpenedPath)
	}
	return session.RawName
}

// shapeSelectionText describes the selection as a shape.
func (application *App) shapeSelectionText(fitted bool) string {
	start, end, selected := application.graph.SelectedSamples(len(application.session.Raw))
	if !selected {
		return "No selection."
	}
	span := fmt.Sprintf("Selected %.1f – %.1f s (%d samples).", float64(start)/samplesPerSecond,
		float64(end)/samplesPerSecond, end-start)
	if !fitted {
		return fmt.Sprintf("%s Too many gaps (under %g %% valid) or flat: not usable as a shape.", span,
			shapeValidShare*100)
	}
	return span + " Its form becomes the template."
}

// addShapeExample adds the selection as a shape example of the chosen type
// and saves the model.
func (application *App) addShapeExample() {
	widgets := application.widgets
	name := application.trainingTypeName()
	example, ok := application.selectionShape(name)
	if !ok || name == "" || name == eventUnclassified {
		return
	}
	application.shapeModel.Examples = append(application.shapeModel.Examples, example)
	application.saveShapeModel(fmt.Sprintf("Added a shape example of %s.", name))
	widgets.trainNewType.SetText("")
	widgets.trainType.Value = name
}

// saveShapeModel writes the shape model file and shows done, or why it
// failed.
func (application *App) saveShapeModel(done string) {
	if err := saveShapeModel(application.directory, application.shapeModel); err != nil {
		application.message = "Cannot save the shape model: " + err.Error()
		return
	}
	application.message = done
}

// deleteShapeExample removes shape example index from the model and saves
// it.
func (application *App) deleteShapeExample(index int) {
	examples := application.shapeModel.Examples
	removed := examples[index]
	application.shapeModel.Examples = slices.Delete(slices.Clone(examples), index, index+1)
	application.saveShapeModel(fmt.Sprintf("Deleted a shape example of %s.", removed.Type))
}

// shapeExampleText is one shape example's line in the list: type, signal,
// length and where it came from.
func shapeExampleText(example ShapeExample) string {
	return fmt.Sprintf("%s · %s · %.1f s · %s @ %.1f s", example.Type, eventSignalNames[example.Signal],
		float64(len(example.Values))/samplesPerSecond, example.Source, float64(example.Start)/samplesPerSecond)
}

// detectorConfigResult is the outcome of an export or import file dialog:
// the message to show, and for an import the config read.
type detectorConfigResult struct {
	message  string
	imported *DetectorConfig
}

// exportDetectorConfig asks where to save the detector config and writes
// it. The dialog blocks, so it runs on its own goroutine;
// receiveDetectorConfig takes the outcome on the window goroutine.
func (application *App) exportDetectorConfig() {
	if application.detectorConfigBusy {
		return
	}
	now := time.Now()
	config := newDetectorConfig(application.settings, application.eventModel, application.shapeModel, now)
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		application.message = "Cannot export the detector config: " + err.Error()
		return
	}
	application.detectorConfigBusy = true
	go func() {
		result := detectorConfigResult{message: "Detector config exported."}
		file, err := application.explorer.CreateFile(detectorConfigFileName(now))
		if err == nil {
			_, err = file.Write(data)
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
		}
		if err != nil {
			result.message = dialogErrorMessage("Cannot export the detector config: ", err)
		}
		application.detectorConfigResults <- result
		application.window.Invalidate()
	}()
}

// importDetectorConfig asks for a detector config file and reads it on its
// own goroutine; receiveDetectorConfig then asks how to apply it.
func (application *App) importDetectorConfig() {
	if application.detectorConfigBusy {
		return
	}
	application.detectorConfigBusy = true
	go func() {
		result := detectorConfigResult{}
		file, err := application.explorer.ChooseFile(".json")
		var data []byte
		if err == nil {
			data, err = io.ReadAll(file)
			file.Close()
		}
		var config DetectorConfig
		if err == nil {
			config, err = parseDetectorConfig(data)
		}
		if err != nil {
			result.message = dialogErrorMessage("Cannot import the detector config: ", err)
		} else {
			result.imported = &config
		}
		application.detectorConfigResults <- result
		application.window.Invalidate()
	}()
}

// dialogErrorMessage is prefix with why a file dialog failed; "" when the
// user cancelled it.
func dialogErrorMessage(prefix string, err error) string {
	if errors.Is(err, explorer.ErrUserDecline) {
		return ""
	}
	return prefix + err.Error()
}

// receiveDetectorConfig shows an export's or import's outcome; an imported
// config opens the question merge or replace.
func (application *App) receiveDetectorConfig() {
	select {
	case result := <-application.detectorConfigResults:
		application.detectorConfigBusy = false
		if result.message != "" {
			application.message = result.message
		}
		if result.imported == nil {
			return
		}
		incoming := *result.imported
		text := fmt.Sprintf("The file has %d sigmoid and %d shape examples (exported %s). Merge adds the new "+
			"examples and keeps the current settings; Replace takes the file's examples and settings. The "+
			"current config is backed up to %s in the data folder first.", len(incoming.EventModel.Examples),
			len(incoming.ShapeModel.Examples), incoming.Exported.Format("2006-01-02 15:04"), detectorBackupFolder)
		application.openChoice("Import detector config", text, "Merge", func() {
			application.applyDetectorConfig(incoming, false)
		}, "Replace", func() {
			application.applyDetectorConfig(incoming, true)
		})
	default:
	}
}

// applyDetectorConfig backs up the current config, then merges the
// incoming examples (keeping the current settings) or replaces the models
// and both detectors' settings with incoming's, and saves.
func (application *App) applyDetectorConfig(incoming DetectorConfig, replace bool) {
	current := newDetectorConfig(application.settings, application.eventModel, application.shapeModel, time.Now())
	backup, err := backupDetectorConfig(application.directory, current)
	if err != nil {
		application.message = "Import cancelled, cannot back up the current detector config: " + err.Error()
		return
	}
	if replace {
		application.eventModel, application.shapeModel = incoming.EventModel, incoming.ShapeModel
		application.settings.Events, application.settings.Shapes = incoming.EventSettings, incoming.ShapeSettings
		widgets := application.widgets
		widgets.eventsEnabled.Value = incoming.EventSettings.Enabled
		widgets.eventsLight.Value = incoming.EventSettings.Light
		widgets.eventsS9705.Value = incoming.EventSettings.S9705
		widgets.syncShapeToggles(incoming.ShapeSettings)
		application.settingsChanged()
	} else {
		application.eventModel, application.shapeModel = mergeDetectorModels(application.eventModel,
			application.shapeModel, incoming)
	}
	if err := saveEventModel(application.directory, application.eventModel); err != nil {
		application.message = "Cannot save the event model: " + err.Error()
		return
	}
	if err := saveShapeModel(application.directory, application.shapeModel); err != nil {
		application.message = "Cannot save the shape model: " + err.Error()
		return
	}
	verb := "merged"
	if replace {
		verb = "replaced"
	}
	application.message = fmt.Sprintf("Detector config %s. Backup: %s", verb, backup)
}

// layoutDetectorConfig: the Detector config card: export the learned
// detectors to one file, or import one.
func (application *App) layoutDetectorConfig(gtx C) D {
	widgets := application.widgets
	if widgets.configExport.Clicked(gtx) {
		application.exportDetectorConfig()
	}
	if widgets.configImport.Clicked(gtx) {
		application.importDetectorConfig()
	}
	return application.card(gtx, "Detector config", func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(application.text("One file with the sigmoid examples, the shape examples and both "+
				"detectors' settings, to back up or to use on another computer. Import backs up the current "+
				"config to "+detectorBackupFolder+" first.", colourMuted)),
			layout.Rigid(func(gtx C) D {
				if application.detectorConfigBusy {
					gtx = gtx.Disabled()
				}
				return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
					return layout.Flex{}.Layout(gtx,
						layout.Rigid(material.Button(application.theme, &widgets.configExport, "Export…").Layout),
						layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
						layout.Rigid(material.Button(application.theme, &widgets.configImport, "Import…").Layout),
					)
				})
			}),
		)
	})
}
