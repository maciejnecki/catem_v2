package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Restart starts new files and a fresh time axis while the Pico's sample
// numbers keep counting; the new raw file names the one it continues.
func TestSessionRestart(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory); err != nil {
		test.Fatal(err)
	}
	session.SetTemp(21.5)
	for sample := uint64(0); sample < 50; sample++ {
		session.AddSample(sample, 1000)
	}
	session.Timed = append(session.Timed, TimedResult{Number: 1})
	firstName := session.RawName
	if err := session.Restart(); err != nil {
		test.Fatal(err)
	}
	for sample := uint64(50); sample < 60; sample++ {
		session.AddSample(sample, 2000)
	}
	session.Stop()

	if len(session.Raw) != 10 || len(session.Timed) != 0 {
		test.Fatalf("after restart: %d samples, %d results", len(session.Raw), len(session.Timed))
	}
	assertClose(test, "first new sample", session.Raw[0], 2000*femtoampsPerCode, 1e-9)
	if session.RawName == firstName || math.IsNaN(session.TempC) {
		test.Fatalf("raw name %q (was %q), temp %v", session.RawName, firstName, session.TempC)
	}
	content, err := os.ReadFile(filepath.Join(directory, session.RawName))
	if err != nil {
		test.Fatal(err)
	}
	text := string(content)
	for _, want := range []string{"# continues," + firstName, "# temp_C,21.50", "\n0,0.00,2000,", "\n9,0.45,2000,"} {
		if !strings.Contains(text, want) {
			test.Fatalf("new raw file lacks %q:\n%s", want, text)
		}
	}
	firstContent, _ := os.ReadFile(filepath.Join(directory, firstName))
	if !strings.Contains(string(firstContent), "\n49,2.45,1000,") {
		test.Fatal("first raw file was not completed")
	}
}

// A note rewrites the timed CSV with the note (quotes escaped) and later
// results are still appended to it.
func TestSessionNoteRewritesTimedFile(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory); err != nil {
		test.Fatal(err)
	}
	for number := 1; number <= 2; number++ {
		result := TimedResult{Number: number, StartClock: "2026-11-16 15:00:00", LengthSeconds: 20, MeanKept: 100,
			Processing: "centred; no rejection"}
		session.Timed = append(session.Timed, result)
		session.saveTimed(result)
	}
	session.SetNote(0, `blank, "dark" cuvette`)
	third := TimedResult{Number: 3, StartClock: "2026-11-16 15:01:00", LengthSeconds: 20, MeanKept: 300}
	session.Timed = append(session.Timed, third)
	session.saveTimed(third)
	session.Stop()
	session.SetNote(2, "after stop")

	content, err := os.ReadFile(filepath.Join(directory, session.TimedName))
	if err != nil {
		test.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	rows := lines[len(lines)-3:]
	if !strings.HasSuffix(rows[0], `"centred; no rejection","blank, ""dark"" cuvette"`) ||
		!strings.HasSuffix(rows[1], `,""`) || !strings.HasPrefix(rows[2], "3,") ||
		!strings.HasSuffix(rows[2], `,"after stop"`) || session.FileError != "" {
		test.Fatalf("timed file rows:\n%s\nerror %q", strings.Join(rows, "\n"), session.FileError)
	}
	if _, err := os.Stat(filepath.Join(directory, session.TimedName+".tmp")); err == nil {
		test.Fatal("temporary file left behind")
	}
}
