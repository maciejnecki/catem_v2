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
// (NaN where samples are missing), the user flags, and the start time, test
// name and board temperature from the "# key,value" comment lines. path
// names the file in the header. Only the timed averages are not loaded.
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
	return session, nil
}

// readTraceComment takes the start time, test name and first board
// temperature from one comment line (without its "#").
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
	}
}

// readTraceRow stores one data row: its fA at index n, after NaN for any
// missing samples, and its flag text, if the file has a flag column.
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
	femtoamps, err := strconv.ParseFloat(strings.TrimSpace(fields[currentColumn]), 64)
	if err != nil {
		return fmt.Errorf("fA: %w", err)
	}
	session.Raw = append(session.Raw, slices.Repeat([]float64{math.NaN()}, index-len(session.Raw))...)
	session.Raw = append(session.Raw, femtoamps)
	if flagColumn, hasFlag := columns["flag"]; hasFlag && flagColumn < len(fields) && fields[flagColumn] != "" {
		session.Flags = append(session.Flags, UserFlag{Index: index, Text: fields[flagColumn]})
	}
	return nil
}
