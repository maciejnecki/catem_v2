package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Restart starts new files and a fresh time axis while the Pico's sample
// numbers keep counting; the new raw file names the one it continues.
func TestSessionRestart(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory, "first"); err != nil {
		test.Fatal(err)
	}
	session.SetTemp(21.5)
	for sample := uint64(0); sample < 50; sample++ {
		session.AddSample(sample, 1000, "-")
	}
	session.Timed = append(session.Timed, TimedResult{Number: 1})
	firstName := session.RawName
	if err := session.Restart(directory, "second"); err != nil {
		test.Fatal(err)
	}
	for sample := uint64(50); sample < 60; sample++ {
		session.AddSample(sample, 2000, "-")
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
	if !strings.HasSuffix(firstName, "_first.csv") || !strings.HasSuffix(session.RawName, "_second.csv") {
		test.Fatalf("raw names %q and %q lack the test names", firstName, session.RawName)
	}
	for _, want := range []string{"# test,second", "# continues," + firstName, "# temp_C,21.50", "\n0,0.00,2000,",
		"\n9,0.45,2000,"} {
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
	if err := session.Start(directory, "notes"); err != nil {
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

// Test names keep letters, digits, '-', '_' and '.'; anything else becomes
// '_', the ends are trimmed and the length is capped.
func TestSanitiseTestName(test *testing.T) {
	cases := map[string]string{
		"0.25 nM - series 1":    "0.25_nM_-_series_1",
		"  DI/water:2 ":         "DI_water_2",
		"???":                   "",
		"_.blank._":             "blank",
		strings.Repeat("a", 80): strings.Repeat("a", testNameLength),
	}
	for typed, want := range cases {
		if got := sanitiseTestName(typed); got != want {
			test.Fatalf("sanitiseTestName(%q) = %q, want %q", typed, got, want)
		}
	}
}

// A comment added after the timed file exists is rewritten into its header,
// above the column names, with the test name; the rows stay.
func TestSessionTimedCommentInHeader(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory, "header"); err != nil {
		test.Fatal(err)
	}
	result := TimedResult{Number: 1, StartClock: "2026-11-19 12:00:00", LengthSeconds: 10, MeanKept: 100}
	session.Timed = append(session.Timed, result)
	session.saveTimed(result)
	session.AddTimedComment("# auto_run,2026-11-19 12:00:10,settle_s,5,reads,3,length_s,10,break_s,0,stop_when_done,true")
	session.Stop()

	if !strings.HasSuffix(session.TimedName, "_header.csv") {
		test.Fatalf("timed name %q lacks the test name", session.TimedName)
	}
	content, err := os.ReadFile(filepath.Join(directory, session.TimedName))
	if err != nil {
		test.Fatal(err)
	}
	text := string(content)
	comment := strings.Index(text, "# auto_run,")
	columns := strings.Index(text, "number,start,")
	if !strings.Contains(text, "# test,header\n") || comment < 0 || comment > columns ||
		!strings.Contains(text, "\n1,2026-11-19 12:00:00,") || session.FileError != "" {
		test.Fatalf("timed file:\n%s\nerror %q", text, session.FileError)
	}
}

// Restart from a session without files (Live View) into a directory starts
// recording there, without a "continues" line.
func TestSessionRestartFromLiveView(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start("", ""); err != nil {
		test.Fatal(err)
	}
	for sample := uint64(0); sample < 20; sample++ {
		session.AddSample(sample, 1000, "-")
	}
	if err := session.Restart(directory, "recorded"); err != nil {
		test.Fatal(err)
	}
	session.AddSample(20, 1000, "-")
	session.Stop()
	content, err := os.ReadFile(filepath.Join(directory, session.RawName))
	if err != nil {
		test.Fatal(err)
	}
	text := string(content)
	if !strings.Contains(text, "# test,recorded\n") || strings.Contains(text, "# continues") ||
		len(session.Raw) != 1 || session.FileError != "" {
		test.Fatalf("raw file:\n%s\nsamples %d error %q", text, len(session.Raw), session.FileError)
	}
}

// A flag waits for its ADC temperature (or tempWait without it), then goes
// with it into the flag and adc_temp_C columns of the first sample after it
// (text quoted, flags before that sample joined) and into the session's
// flags; other samples have empty fields. The start and the stop are marked
// with their temperatures the same way.
func TestSessionFlags(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory, "flags"); err != nil {
		test.Fatal(err)
	}
	session.SetTemp(21)
	session.AddSample(0, 1000, "-")
	session.SetRTD(23.456, "00")
	if !session.AddFlag(`50Hz "burst"`) || session.AddFlag("second") {
		test.Fatal("the two flags should ask for one reading")
	}
	session.AddSample(1, 1000, "-")
	if len(session.Flags) != 0 {
		test.Fatal("a flag was written before its temperature")
	}
	session.SetTemp(22.5)
	session.AddSample(2, 1000, "-")
	session.AddSample(3, 1000, "T")
	session.AddFlag("")
	session.SetRTD(-242.02, "84")
	session.tempRequested = time.Now().Add(-tempWait)
	session.AddSample(4, 1000, "-")
	if !session.RequestStop() || session.StopReady() {
		test.Fatal("the stop should wait for a reading")
	}
	session.SetTemp(23)
	session.AddSample(5, 1000, "-")
	if !session.StopReady() {
		test.Fatal("the stop mark was not written")
	}
	session.Stop()

	if session.RTD != "fault 84" {
		test.Fatalf("RTD shows %q", session.RTD)
	}
	if len(session.Flags) != 2 || session.Flags[0] != (UserFlag{Index: 2, Text: `50Hz "burst"; second`, TempC: 22.5}) ||
		session.Flags[1].Index != 4 || session.Flags[1].Text != "" || !math.IsNaN(session.Flags[1].TempC) {
		test.Fatalf("flags %+v", session.Flags)
	}
	if len(session.TempMarks) != 2 || session.TempMarks[0] != (UserFlag{Index: 0, Text: markStart, TempC: 21}) ||
		session.TempMarks[1] != (UserFlag{Index: 5, Text: markStop, TempC: 23}) {
		test.Fatalf("temperature marks %+v", session.TempMarks)
	}
	content, err := os.ReadFile(filepath.Join(directory, session.RawName))
	if err != nil {
		test.Fatal(err)
	}
	text := string(content)
	for _, want := range []string{"\nn,t_s,code,fA,adc_flag,rtd_C,adc_temp_C,s9705_count,flag,led\n",
		"\n# temp_C,21.00\n0,0.00,1000,35.7389,-,,21.00,,,\n", "\n1,0.05,1000,35.7389,-,23.46,,,,\n",
		"\n2,0.10,1000,35.7389,-,,22.50,,\"50Hz \"\"burst\"\"; second\",\n", "\n3,0.15,1000,35.7389,T,,,,,\n",
		"\n# rtd_fault,84\n4,0.20,1000,35.7389,-,,,,\"\",\n", "\n5,0.25,1000,35.7389,-,,23.00,,,\n"} {
		if !strings.Contains(text, want) {
			test.Fatalf("raw file lacks %q:\n%s", want, text)
		}
	}

	if strings.Count(text, "# temp_C") != 1 {
		test.Fatalf("the board temperature line should appear once:\n%s", text)
	}

	// No flags outside an acquisition
	session.AddFlag("after stop")
	if session.pendingFlags != nil {
		test.Fatal("a flag was kept after Stop")
	}
}

// A periodic reading is a temperature mark without text; a stop that gets
// no reading is still marked, on the last sample, without a temperature.
func TestPeriodicTempAndStopWithoutReading(test *testing.T) {
	var session Session
	if err := session.Start("", "periodic"); err != nil {
		test.Fatal(err)
	}
	session.SetTemp(20)
	session.AddSample(0, 1000, "-")
	if !session.RequestTemp() {
		test.Fatal("the periodic reading should be asked for")
	}
	session.SetTemp(20.5)
	session.AddSample(1, 1000, "-")
	session.RequestStop()
	session.Stop()
	marks := session.TempMarks
	if len(marks) != 3 || marks[1] != (UserFlag{Index: 1, Text: "", TempC: 20.5}) || marks[2].Index != 1 ||
		marks[2].Text != markStop || !math.IsNaN(marks[2].TempC) {
		test.Fatalf("temperature marks %+v", marks)
	}
}
