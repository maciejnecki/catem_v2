package main

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// readRawTrace reads a raw CSV saved by this app (raw_<start>_<test>.csv)
// into a stopped session for review: the fA of every sample at its index n
// (NaN where samples are missing), the S9705 counts, the user flags, the ADC temperature marks
// (see labelTempMarks), and the start time, test name and board temperature
// from the "# key,value" comment lines, with the "# event", "# shape" and
// "# cycle,start" lines. path names the file in the header.
// Only the timed averages are not loaded.
func readRawTrace(reader io.Reader, path string) (*Session, error) {
	session := &Session{TempC: math.NaN(), OpenedPath: path, RawName: filepath.Base(path)}
	scanner := bufio.NewScanner(reader)
	columns := map[string]int{}
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())

		// Comment lines carry the session's details; unknown ones are skipped
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			session.readTraceComment(strings.TrimSpace(strings.TrimPrefix(line, "#")))
			continue
		}
		fields, err := csv.NewReader(strings.NewReader(line)).Read()
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNumber, err)
		}

		// The first other line names the columns; n and fA are needed
		if len(columns) == 0 {
			for index, name := range fields {
				columns[strings.TrimSpace(name)] = index
			}
			_, hasIndex := columns["n"]
			_, hasCurrent := columns["fA"]
			if !hasIndex || !hasCurrent {
				return nil, fmt.Errorf("not a CATEM universal raw file: no n and fA columns")
			}
			continue
		}
		if err := session.readTraceRow(fields, columns); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNumber, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(session.Raw) == 0 {
		return nil, fmt.Errorf("no samples in the file")
	}
	session.labelTempMarks()
	return session, nil
}

// labelTempMarks names the ADC temperature marks read from a file, which
// holds only their temperatures: one on the first sample is the start, one
// on the last sample the stop; the rest are periodic readings.
func (session *Session) labelTempMarks() {
	for index := range session.TempMarks {
		mark := &session.TempMarks[index]
		switch mark.Index {
		case 0:
			mark.Text = markStart
		case len(session.Raw) - 1:
			mark.Text = markStop
		}
	}
}

// readTraceComment takes the start time, test name, first board
// temperature, an event, a shape or a cycle start from one comment line
// (without its "#").
func (session *Session) readTraceComment(comment string) {
	key, value, found := strings.Cut(comment, ",")
	if !found {
		return
	}
	switch key {
	case "start":
		if start, err := time.ParseInLocation("2006-01-02 15:04:05", value, time.Local); err == nil {
			session.StartTime = start
		}
	case "test":
		session.TestName = value
	case "temp_C":
		if temp, err := strconv.ParseFloat(value, 64); err == nil && math.IsNaN(session.TempC) {
			session.TempC = temp
		}
	case "event":
		if event, ok := parseEventComment(value); ok {
			session.Events = append(session.Events, event)
		}
	case "shape":
		if event, ok := parseShapeComment(value); ok {
			session.ShapeEvents = append(session.ShapeEvents, event)
		}
	case "cycle":
		fields := strings.Split(value, ",")
		if len(fields) < 2 || fields[0] != "start" {
			return
		}
		if sample, err := strconv.Atoi(strings.TrimSpace(fields[1])); err == nil {
			session.CycleStarts = append(session.CycleStarts, sample)
		}
	}
}

// parseEventComment reads the fields of a "# event" line after its key (see
// Session.AddEvent); ok is false for a malformed line, which is skipped.
func parseEventComment(value string) (DetectedEvent, bool) {
	fields, err := csv.NewReader(strings.NewReader(value)).Read()
	if err != nil || len(fields) < 9 {
		return DetectedEvent{}, false
	}
	event := DetectedEvent{Signal: fields[0], Type: fields[1], Score: math.NaN()}
	numbers := []*int{&event.Start, &event.Mid, &event.End}
	for index, target := range numbers {
		if *target, err = strconv.Atoi(fields[2+index]); err != nil {
			return DetectedEvent{}, false
		}
	}
	levels := []*float64{&event.From, &event.To, &event.RatePerSecond}
	for index, target := range levels {
		if *target, err = strconv.ParseFloat(fields[5+index], 64); err != nil {
			return DetectedEvent{}, false
		}
	}
	if score, err := strconv.ParseFloat(fields[8], 64); err == nil {
		event.Score = score
	}
	return event, true
}

// parseShapeComment reads the fields of a "# shape" line after its key (see
// Session.AddShapeEvent); ok is false for a malformed line, which is
// skipped.
func parseShapeComment(value string) (ShapeEvent, bool) {
	fields, err := csv.NewReader(strings.NewReader(value)).Read()
	if err != nil || len(fields) < 6 {
		return ShapeEvent{}, false
	}
	event := ShapeEvent{Signal: fields[0], Type: fields[1]}
	numbers := []*int{&event.Start, &event.End}
	for index, target := range numbers {
		if *target, err = strconv.Atoi(fields[2+index]); err != nil {
			return ShapeEvent{}, false
		}
	}
	reals := []*float64{&event.Score, &event.Stretch}
	for index, target := range reals {
		if *target, err = strconv.ParseFloat(fields[4+index], 64); err != nil {
			return ShapeEvent{}, false
		}
	}
	return event, true
}

// readTraceRow stores one data row: its fA (NaN if empty) and S9705 count at
// index n, after NaN for any missing samples, its flag text, if the file has
// a flag column, and its ADC temperature, if the file has an adc_temp_C
// column: with the flag, or else as a temperature mark.
func (session *Session) readTraceRow(fields []string, columns map[string]int) error {
	indexColumn, currentColumn := columns["n"], columns["fA"]
	if len(fields) <= max(indexColumn, currentColumn) {
		return fmt.Errorf("too few values")
	}
	index, err := strconv.Atoi(strings.TrimSpace(fields[indexColumn]))
	if err != nil {
		return fmt.Errorf("sample number: %w", err)
	}
	if index < len(session.Raw) {
		return fmt.Errorf("sample number %d is not after %d", index, len(session.Raw)-1)
	}
	femtoamps := math.NaN()
	if currentText := strings.TrimSpace(fields[currentColumn]); currentText != "" {
		femtoamps, err = strconv.ParseFloat(currentText, 64)
		if err != nil {
			return fmt.Errorf("fA: %w", err)
		}
	}
	count, err := session.readTraceCount(fields, columns)
	if err != nil {
		return err
	}
	missing := slices.Repeat([]float64{math.NaN()}, index-len(session.Raw))
	session.Raw = append(append(session.Raw, missing...), femtoamps)
	session.S9705 = append(append(session.S9705, missing...), count)
	session.LED = ""
	if ledColumn, hasLED := columns["led"]; hasLED && ledColumn < len(fields) {
		session.LED = strings.TrimSpace(fields[ledColumn])
	}
	session.markLED(index)
	temp := math.NaN()
	if tempColumn, hasTemp := columns["adc_temp_C"]; hasTemp && tempColumn < len(fields) && fields[tempColumn] != "" {
		temp, err = strconv.ParseFloat(strings.TrimSpace(fields[tempColumn]), 64)
		if err != nil {
			return fmt.Errorf("adc_temp_C: %w", err)
		}
	}
	if flagColumn, hasFlag := columns["flag"]; hasFlag && flagColumn < len(fields) && fields[flagColumn] != "" {
		session.Flags = append(session.Flags, UserFlag{Index: index, Text: fields[flagColumn], TempC: temp})
	} else if !math.IsNaN(temp) {
		session.TempMarks = append(session.TempMarks, UserFlag{Index: index, Text: "", TempC: temp})
	}
	return nil
}

// readTraceCount returns a row's S9705 count from the session start, added
// up from its s9705_count cell as while acquiring (see addS9705Count); NaN
// if the file has no such column or the cell is empty.
func (session *Session) readTraceCount(fields []string, columns map[string]int) (float64, error) {
	countColumn, hasCount := columns["s9705_count"]
	if !hasCount || countColumn >= len(fields) || strings.TrimSpace(fields[countColumn]) == "" {
		return math.NaN(), nil
	}
	count, err := strconv.ParseUint(strings.TrimSpace(fields[countColumn]), 10, 32)
	if err != nil {
		return math.NaN(), fmt.Errorf("s9705_count: %w", err)
	}
	return session.addS9705Count(uint32(count)), nil
}
