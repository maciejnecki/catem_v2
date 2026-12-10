package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"gioui.org/widget"
)

// boardField is one heater setting of the Settings tab: the name its "set"
// command uses, its label, unit, display format and value check.
type boardField struct {
	key, label, unit, format string
	value                    func(BoardConfig) float64
	check                    func(float64) error
	invalidatesCalibration   bool
}

func positive(value float64) error {
	if value <= 0 {
		return errors.New("must be above 0")
	}
	return nil
}

func anyValue(float64) error { return nil }

// boardFields are the settings in the order shown. A change to the block
// mass or the heater power discards the board's learned model.
var boardFields = []boardField{
	{key: "setpoint", label: "Setpoint", unit: "°C", format: "%.2f",
		value: func(config BoardConfig) float64 { return config.Setpoint }, check: anyValue},
	{key: "hold_s", label: "Hold time", unit: "s", format: "%.0f",
		value: func(config BoardConfig) float64 { return config.HoldS },
		check: func(value float64) error {
			if value < 0 || value != math.Trunc(value) {
				return errors.New("must be whole seconds, 0 or more")
			}
			return nil
		}},
	{key: "rref", label: "Reference resistor", unit: "Ω", format: "%.2f",
		value: func(config BoardConfig) float64 { return config.Rref }, check: positive},
	{key: "cal_offset", label: "PT1000 calibration offset", unit: "K", format: "%.3f",
		value: func(config BoardConfig) float64 { return config.CalOffset }, check: anyValue},
	{key: "mass_g", label: "Block mass", unit: "g", format: "%.2f",
		value: func(config BoardConfig) float64 { return config.MassG }, check: positive,
		invalidatesCalibration: true},
	{key: "p_real", label: "Heater power (measured)", unit: "W", format: "%.2f",
		value: func(config BoardConfig) float64 { return config.PReal },
		check: func(value float64) error {
			if value < 1 || value > 200 {
				return errors.New("must be 1 to 200 W")
			}
			return nil
		},
		invalidatesCalibration: true},
}

// text is the field's value in config as shown in its editor.
func (field boardField) text(config BoardConfig) string {
	return fmt.Sprintf(field.format, field.value(config))
}

// parseSetting reads a typed number; a decimal comma is accepted.
func parseSetting(text string) (float64, error) {
	return strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(text), ",", "."), 64)
}

// BoardForm is the Settings tab: one editor per boardField, filled from the
// board's @cfg. The board is the source of truth; nothing is saved here.
type BoardForm struct {
	editors       [6]widget.Editor
	shown         BoardConfig
	known         bool
	apply, revert widget.Clickable
}

// Receive shows a new @cfg. A field the user has changed and not applied
// keeps the typed text.
func (form *BoardForm) Receive(config BoardConfig) {
	for index, field := range boardFields {
		editor := &form.editors[index]
		editor.SingleLine = true
		if !form.known || !form.Changed(index) {
			editor.SetText(field.text(config))
		}
	}
	form.shown, form.known = config, true
}

// Revert puts the board's values back into every field.
func (form *BoardForm) Revert() {
	if !form.known {
		return
	}
	for index, field := range boardFields {
		form.editors[index].SetText(field.text(form.shown))
	}
}

// Changed reports whether a field's text differs from the board's value.
func (form *BoardForm) Changed(index int) bool {
	field := boardFields[index]
	typed := form.editors[index].Text()
	value, err := parseSetting(typed)
	if err != nil {
		return strings.TrimSpace(typed) != field.text(form.shown)
	}
	return fmt.Sprintf(field.format, value) != field.text(form.shown)
}

// Commands are the "set" lines for the changed fields, then "save" so the
// values survive a reboot; invalidates is true when the block mass or the
// heater power changes (the board then needs calibrating again). An error
// names the first field that is not a valid value; then nothing is sent.
func (form *BoardForm) Commands() (commands []string, invalidates bool, err error) {
	if !form.known {
		return nil, false, errors.New("no settings from the board yet")
	}
	for index, field := range boardFields {
		if !form.Changed(index) {
			continue
		}
		value, parseErr := parseSetting(form.editors[index].Text())
		if parseErr != nil {
			return nil, false, fmt.Errorf("%s: not a number", field.label)
		}
		if checkErr := field.check(value); checkErr != nil {
			return nil, false, fmt.Errorf("%s %s", field.label, checkErr)
		}
		commands = append(commands, "set "+field.key+" "+strconv.FormatFloat(value, 'f', -1, 64))
		invalidates = invalidates || field.invalidatesCalibration
	}
	if len(commands) > 0 {
		commands = append(commands, "save")
	}
	return commands, invalidates, nil
}

// applyBoardSettings sends the changed settings, after a warning if they
// discard the calibration. Only while the heater is at rest.
func (application *App) applyBoardSettings() {
	if !application.heaterIdle() || application.cycleActive {
		application.message = "Settings can be changed only while the heater is idle."
		return
	}
	commands, invalidates, err := application.widgets.board.Commands()
	switch {
	case err != nil:
		application.message = "Settings not applied: " + err.Error() + "."
		return
	case len(commands) == 0:
		application.message = "No setting was changed."
		return
	}
	send := func() {
		for _, command := range commands {
			application.send(command)
		}
		application.message = "Settings sent to the board and saved."
	}
	if invalidates {
		application.openConfirm("Change the block", "A new block mass or heater power discards the board's "+
			"calibration: you will need to run Calibrate system again before the next cycle.", "Apply", send)
		return
	}
	send()
}
