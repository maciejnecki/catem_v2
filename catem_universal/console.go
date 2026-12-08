package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// consoleLines is how many lines the Heater tab's console keeps.
const consoleLines = 2000

// ConsoleLine is one console line: received from the board, or a command
// sent to it.
type ConsoleLine struct {
	Time time.Time
	Sent bool
	Text string
}

// Console keeps the newest consoleLines lines, oldest first.
type Console struct {
	Lines []ConsoleLine
}

// Add appends a line, dropping the oldest beyond consoleLines.
func (console *Console) Add(line ConsoleLine) {
	console.Lines = append(console.Lines, line)
	if excess := len(console.Lines) - consoleLines; excess > 0 {
		console.Lines = append(console.Lines[:0], console.Lines[excess:]...)
	}
}

// consoleFlushInterval: the log is written to disk at least this often while
// lines arrive.
const consoleFlushInterval = time.Second

// ConsoleLog appends every console line to a log file per day,
// <directory>/console/console_YYYYMMDD.log, as "HH:MM:SS.mmm < line" for a
// line from the board and "HH:MM:SS.mmm > command" for a command sent. A new
// file starts with the first line after midnight; an existing day's file is
// appended to.
type ConsoleLog struct {
	directory string
	day       string
	file      *os.File
	writer    *bufio.Writer
	flushed   time.Time
}

// NewConsoleLog logs into directory's console folder.
func NewConsoleLog(directory string) *ConsoleLog {
	return &ConsoleLog{directory: filepath.Join(directory, "console")}
}

// consoleLogName is the file name for a day.
func consoleLogName(day time.Time) string {
	return "console_" + day.Format("20060102") + ".log"
}

// Write appends one line, switching files when the line's day differs from
// the open file's.
func (log *ConsoleLog) Write(line ConsoleLine) error {
	day := line.Time.Format("20060102")
	if log.file == nil || day != log.day {
		if err := log.open(line.Time); err != nil {
			return err
		}
	}
	direction := "<"
	if line.Sent {
		direction = ">"
	}
	if _, err := fmt.Fprintf(log.writer, "%s %s %s\n", line.Time.Format("15:04:05.000"), direction,
		line.Text); err != nil {
		return err
	}
	if line.Time.Sub(log.flushed) >= consoleFlushInterval {
		return log.Flush(line.Time)
	}
	return nil
}

// open closes the current file and opens (appending) the one for day.
func (log *ConsoleLog) open(day time.Time) error {
	log.Close()
	if err := os.MkdirAll(log.directory, 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(log.directory, consoleLogName(day)),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	log.file, log.writer, log.day = file, bufio.NewWriter(file), day.Format("20060102")
	return nil
}

// Flush writes the buffered lines to the file.
func (log *ConsoleLog) Flush(now time.Time) error {
	log.flushed = now
	if log.writer == nil {
		return nil
	}
	return log.writer.Flush()
}

// FlushIfDue flushes when lines have waited consoleFlushInterval.
func (log *ConsoleLog) FlushIfDue(now time.Time) {
	if log.writer != nil && log.writer.Buffered() > 0 && now.Sub(log.flushed) >= consoleFlushInterval {
		log.Flush(now)
	}
}

// Close flushes and closes the open file.
func (log *ConsoleLog) Close() {
	if log.file == nil {
		return
	}
	log.writer.Flush()
	log.file.Close()
	log.file, log.writer = nil, nil
}
