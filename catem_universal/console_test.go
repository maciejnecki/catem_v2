package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The console keeps the newest lines only.
func TestConsoleLimit(test *testing.T) {
	var console Console
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	for index := range consoleLines + 5 {
		console.Add(ConsoleLine{Time: start.Add(time.Duration(index) * time.Second), Text: "x"})
	}
	if len(console.Lines) != consoleLines {
		test.Fatalf("%d lines kept", len(console.Lines))
	}
	if first := console.Lines[0].Time; !first.Equal(start.Add(5 * time.Second)) {
		test.Errorf("oldest line kept is from %v", first)
	}
}

// One file per day, named by the line's date; a new file after midnight;
// reopening a day appends.
func TestConsoleLogDays(test *testing.T) {
	directory := test.TempDir()
	log := NewConsoleLog(directory)
	evening := time.Date(2026, 12, 4, 23, 59, 59, 500e6, time.Local)
	log.Write(ConsoleLine{Time: evening, Sent: true, Text: "status"})
	log.Write(ConsoleLine{Time: evening.Add(time.Second), Text: "[CMD] stopped"})
	log.Close()

	again := NewConsoleLog(directory)
	again.Write(ConsoleLine{Time: evening.Add(time.Minute), Text: "@hs,IDLE"})
	again.Close()

	first := readLog(test, directory, "console_20261204.log")
	if first != "23:59:59.500 > status\n" {
		test.Errorf("4 December:\n%q", first)
	}
	second := readLog(test, directory, "console_20261205.log")
	want := "00:00:00.500 < [CMD] stopped\n00:00:59.500 < @hs,IDLE\n"
	if second != want {
		test.Errorf("5 December:\n%q\nwant\n%q", second, want)
	}
}

// Lines reach the file within the flush interval while lines arrive, and
// on FlushIfDue.
func TestConsoleLogFlush(test *testing.T) {
	directory := test.TempDir()
	log := NewConsoleLog(directory)
	defer log.Close()
	start := time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)
	log.Write(ConsoleLine{Time: start, Text: "first"})
	log.Write(ConsoleLine{Time: start.Add(100 * time.Millisecond), Text: "second"})
	if got := readLog(test, directory, "console_20261204.log"); strings.Contains(got, "second") {
		test.Fatalf("flushed before the interval: %q", got)
	}
	log.FlushIfDue(start.Add(2 * time.Second))
	if got := readLog(test, directory, "console_20261204.log"); !strings.Contains(got, "second") {
		test.Errorf("not flushed when due: %q", got)
	}
}

func readLog(test *testing.T, directory, name string) string {
	test.Helper()
	data, err := os.ReadFile(filepath.Join(directory, "console", name))
	if err != nil {
		test.Fatal(err)
	}
	return string(data)
}

// Text gives the lines as the terminal shows them, one per line.
func TestConsoleText(test *testing.T) {
	var console Console
	at := time.Date(2026, 12, 9, 14, 5, 7, 0, time.Local)
	console.Add(ConsoleLine{Time: at, Text: "@hs,IDLE"})
	console.Add(ConsoleLine{Time: at, Sent: true, Text: "status"})
	console.Add(ConsoleLine{Time: at, Text: "[CAL] ok"})
	if got, want := console.Text(0, 2), "14:05:07 < @hs,IDLE\n14:05:07 > status\n14:05:07 < [CAL] ok\n"; got != want {
		test.Errorf("all: %q\nwant %q", got, want)
	}
	if got, want := console.Text(1, 1), "14:05:07 > status\n"; got != want {
		test.Errorf("one: %q\nwant %q", got, want)
	}
	if got := console.Text(-3, 99); strings.Count(got, "\n") != 3 {
		test.Errorf("clamped: %q", got)
	}
	if got := (&Console{}).Text(0, -1); got != "" {
		test.Errorf("empty: %q", got)
	}
}

// A selection stays on its lines while old lines are trimmed, shrinks as
// they go, and is gone after Clear.
func TestConsoleSelectionKeepsLines(test *testing.T) {
	var console Console
	for index := range consoleLines {
		console.Add(ConsoleLine{Text: strconv.Itoa(index)})
	}
	selection := consoleSelection{anchor: console.Dropped + 3, end: console.Dropped + 1, active: true}
	from, to, ok := selection.Range(&console)
	if !ok || from != 1 || to != 3 || selection.Count(&console) != 3 {
		test.Fatalf("range %d..%d %v", from, to, ok)
	}
	console.Add(ConsoleLine{Text: "new"})
	console.Add(ConsoleLine{Text: "newer"})
	from, to, _ = selection.Range(&console)
	if console.Lines[from].Text != "2" || console.Lines[to].Text != "3" {
		test.Errorf("after trimming: %q..%q", console.Lines[from].Text, console.Lines[to].Text)
	}
	if !selection.Contains(&console, from) || selection.Contains(&console, to+1) {
		test.Error("Contains disagrees with Range")
	}
	console.Clear()
	if _, _, ok := selection.Range(&console); ok || len(console.Lines) != 0 {
		test.Error("selection still valid after Clear")
	}
	console.Add(ConsoleLine{Text: "after clear"})
	if selection.Contains(&console, 0) {
		test.Error("an old selection matches a new line")
	}
	if _, _, ok := (consoleSelection{}).Range(&console); ok {
		test.Error("an empty selection has a range")
	}
}

// rowAt finds the line under the pointer and clamps above and below.
func TestConsoleRowAt(test *testing.T) {
	rows := consoleRows(10, 5, map[int]int{9: 20, 10: 20, 11: 40, 12: 20})
	want := []consoleRow{{10, -5, 15}, {11, 15, 55}, {12, 55, 75}}
	if !slices.Equal(rows, want) {
		test.Fatalf("rows %v\nwant %v", rows, want)
	}
	for _, check := range []struct {
		y, index    int
		below, okay bool
	}{
		{-20, 10, false, true}, {0, 10, false, true}, {15, 11, false, true}, {54, 11, false, true},
		{60, 12, false, true}, {75, 12, true, true}, {300, 12, true, true},
	} {
		index, below, ok := rowAt(rows, check.y)
		if index != check.index || below != check.below || ok != check.okay {
			test.Errorf("y %d: %d %v %v, want %d %v %v", check.y, index, below, ok, check.index, check.below, check.okay)
		}
	}
	if _, _, ok := rowAt(nil, 0); ok {
		test.Error("a row in an empty list")
	}
}
