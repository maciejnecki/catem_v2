package main

import (
	"os"
	"path/filepath"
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
