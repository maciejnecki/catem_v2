package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// TimedResult is one timed average over session samples [StartIndex, EndIndex).
// Kept = raw samples left after rejection; processed = after the whole chain.
type TimedResult struct {
	Number        int
	StartClock    string
	StartIndex    int
	EndIndex      int
	LengthSeconds float64
	MeanKept      float64
	SdKept        float64
	Used          int
	Rejected      int
	Missing       int
	MeanProcessed float64
	SdProcessed   float64
	S9705Hz       float64
	Processing    string
	Note          string
}

// UserFlag is a marked event: its text and the session sample that carries
// it, with the ADC temperature taken for it (NaN when none came). Besides the
// user's flags, the start, the stop and each periodic temperature reading
// are marked the same way (Session.TempMarks).
type UserFlag struct {
	Index int
	Text  string
	TempC float64
}

// tempWait is how long marks wait for their ADC temperature reading before
// they are written without one.
const tempWait = time.Second

// Labels of the start and stop marks.
const (
	markStart = "start"
	markStop  = "stop"
)

// Session is one acquisition from Start to Stop: every conversion in fA,
// indexed from the session start (NaN = missing), its raw CSV, the user
// flags and the timed averages with their CSV. TestName is part of both file
// names. OpenedPath is set when the session is a saved raw CSV opened for
// review rather than an acquisition. RTD is the latest mainboard RTD reading
// as shown on screen (ESP32-C6 only; empty without one). S9705 holds the
// S9705 edge count at every sample, counted from the session start (NaN =
// none; ESP32-C6 only). TempMarks are the start, stop and periodic ADC
// temperature marks, apart from the user's Flags. LED is the LED state the
// board last reported, written in each sample's led cell (set by the app
// before each sample); LEDSpans are the runs of samples with red or blue on.
// Events are the sigmoid events detected (or read from the file),
// ShapeEvents the arbitrary shapes, and CycleStarts the samples at which
// heater cycles started.
type Session struct {
	Active      bool
	StartTime   time.Time
	TestName    string
	Raw         []float64
	TempC       float64
	Gaps        uint64
	Timeouts    uint64
	Dropped     uint64
	RawName     string
	TimedName   string
	FileError   string
	Timed       []TimedResult
	Pending     *TimedResult
	Flags       []UserFlag
	TempMarks   []UserFlag
	OpenedPath  string
	RTD         string
	S9705       []float64
	LED         string
	LEDSpans    []LEDSpan
	Events      []DetectedEvent
	ShapeEvents []ShapeEvent
	CycleStarts []int

	directory      string
	pendingFlags   []string
	pendingMarks   []string
	tempRequested  time.Time
	tempReading    float64
	pendingRTD     string
	pendingCount   *s9705Reading
	countTotal     uint64
	lastCount      uint32
	haveCount      bool
	indexOffset    int64
	rebase         bool
	lastSampleWall time.Time
	rawFile        *os.File
	rawWriter      *bufio.Writer
	lastFlush      time.Time
	timedFile      *os.File
	timedComments  []string
}

// LEDSpan is a run of samples [Start, End) during which the board reported
// one LED on: Colour is "red" or "blue".
type LEDSpan struct {
	Colour     string
	Start, End int
}

// markLED adds sample index to the LED spans when LED is red or blue: it
// extends the last span when that has the same colour and ends just before
// index, else starts a new one. Off, unknown and skipped samples end a span.
func (session *Session) markLED(index int) {
	if session.LED != "red" && session.LED != "blue" {
		return
	}
	if count := len(session.LEDSpans); count > 0 {
		last := &session.LEDSpans[count-1]
		if last.Colour == session.LED && last.End == index {
			last.End = index + 1
			return
		}
	}
	session.LEDSpans = append(session.LEDSpans, LEDSpan{Colour: session.LED, Start: index, End: index + 1})
}

// sanitiseTestName makes a typed test name safe in a file name on Mac and
// Windows: letters, digits, '-', '_' and '.' are kept, anything else (spaces
// included) becomes '_', leading and trailing '_' and '.' are dropped, and
// at most testNameLength characters are kept. An empty result means no
// usable name.
func sanitiseTestName(name string) string {
	var builder strings.Builder
	for _, character := range strings.TrimSpace(name) {
		if unicode.IsLetter(character) || unicode.IsDigit(character) || strings.ContainsRune("-_.", character) {
			builder.WriteRune(character)
		} else {
			builder.WriteRune('_')
		}
	}
	characters := []rune(strings.Trim(builder.String(), "_."))
	if len(characters) > testNameLength {
		characters = characters[:testNameLength]
	}
	return strings.Trim(string(characters), "_.")
}

// testNameLength is the longest test name kept in a file name.
const testNameLength = 60

// createExclusive creates prefix_YYYYMMDD_HHMMSS_testName.csv in directory
// (without _testName when it is empty), adding _2, _3, ... rather than
// overwriting an existing file.
func createExclusive(directory, prefix string, start time.Time, testName string) (*os.File, string, error) {
	stamp := start.Format("20060102_150405")
	if testName != "" {
		stamp += "_" + testName
	}
	for attempt := 1; attempt < 100; attempt++ {
		name := fmt.Sprintf("%s_%s.csv", prefix, stamp)
		if attempt > 1 {
			name = fmt.Sprintf("%s_%s_%d.csv", prefix, stamp, attempt)
		}
		file, err := os.OpenFile(filepath.Join(directory, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return file, name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, name, err
		}
	}
	return nil, "", fmt.Errorf("too many %s files for %s", prefix, stamp)
}

// Start begins a new session named testName and its raw CSV in directory.
// An empty directory (simulation) saves no files.
func (session *Session) Start(directory, testName string) error {
	*session = Session{directory: directory, StartTime: time.Now(), TestName: testName, TempC: math.NaN(),
		tempReading: math.NaN()}
	session.awaitTemp(markStart)
	if directory == "" {
		session.Active = true
		return nil
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	file, name, err := createExclusive(directory, "raw", session.StartTime, testName)
	if err != nil {
		return fmt.Errorf("cannot create the raw file: %w", err)
	}
	session.rawFile, session.RawName = file, name
	session.rawWriter = bufio.NewWriter(file)
	fmt.Fprintf(session.rawWriter, "# CATEM universal raw stream\n# start,%s\n# test,%s\n# fa_per_code,%.9f\n"+
		"n,t_s,code,fA,adc_flag,rtd_C,adc_temp_C,s9705_count,flag,led\n", session.StartTime.Format("2006-01-02 15:04:05"), testName, femtoampsPerCode)
	session.Active = true
	return nil
}

// Restart closes the session's files and starts new ones in directory (none
// when empty) while the Pico keeps streaming: the samples, the timed averages
// and the time axis start again at 0. The board temperature (measured when
// streaming started) and the on-screen RTD reading are carried over, and
// the new raw file, named testName,
// names the file it continues, if there was one.
func (session *Session) Restart(directory, testName string) error {
	previousName, temp, rtd := session.RawName, session.TempC, session.RTD
	session.Stop()
	if err := session.Start(directory, testName); err != nil {
		return err
	}
	session.rebase = true
	if session.rawWriter != nil && previousName != "" {
		fmt.Fprintf(session.rawWriter, "# continues,%s\n", previousName)
	}
	if !math.IsNaN(temp) {
		session.recordBoardTemp(temp)
	}
	session.RTD = rtd
	return nil
}

// Stop ends the session and closes its files; the data stays for viewing. A
// stop mark still waiting for its temperature is placed on the last sample
// without one.
func (session *Session) Stop() {
	if slices.Contains(session.pendingMarks, markStop) && len(session.Raw) > 0 {
		session.TempMarks = append(session.TempMarks, UserFlag{Index: len(session.Raw) - 1, Text: markStop,
			TempC: math.NaN()})
	}
	session.pendingMarks, session.pendingFlags, session.tempRequested = nil, nil, time.Time{}
	if session.rawWriter != nil {
		session.writeFailure(session.rawWriter.Flush())
		session.rawFile.Close()
		session.rawWriter, session.rawFile = nil, nil
	}
	if session.timedFile != nil {
		session.timedFile.Close()
		session.timedFile = nil
	}
	session.Pending = nil
	session.Active = false
}

// writeFailure keeps the first file error for the status line.
func (session *Session) writeFailure(err error) {
	if err != nil && session.FileError == "" {
		session.FileError = err.Error()
	}
}

// SetTemp takes an ADC temperature reading (sent when streaming starts and
// on each "temp" command): the next sample carries it in adc_temp_C, with
// the marks waiting for it. The first one is also the session's board
// temperature.
func (session *Session) SetTemp(temp float64) {
	session.recordBoardTemp(temp)
	session.tempReading = temp
}

// recordBoardTemp keeps the session's first board temperature and writes it
// as the raw file's "# temp_C" line.
func (session *Session) recordBoardTemp(temp float64) {
	if !math.IsNaN(session.TempC) {
		return
	}
	session.TempC = temp
	if session.rawWriter != nil {
		fmt.Fprintf(session.rawWriter, "# temp_C,%.2f\n", temp)
	}
}

// awaitTemp adds a mark (markStart, markStop, or "" for a periodic reading)
// that waits for the next ADC temperature, and reports whether a reading has
// to be asked for: false when one already is.
func (session *Session) awaitTemp(label string) bool {
	session.pendingMarks = append(session.pendingMarks, label)
	return session.startTempWait()
}

// startTempWait starts the wait for an ADC temperature unless one is under
// way, and reports whether it started.
func (session *Session) startTempWait() bool {
	if !session.tempRequested.IsZero() {
		return false
	}
	session.tempRequested = time.Now()
	return true
}

// RequestTemp marks a periodic ADC temperature reading while acquiring and
// reports whether the reading has to be asked for.
func (session *Session) RequestTemp() bool {
	return session.Active && session.awaitTemp("")
}

// RequestStop marks the stop while acquiring and reports whether its ADC
// temperature has to be asked for; the stop itself waits for StopReady.
func (session *Session) RequestStop() bool {
	return session.Active && !slices.Contains(session.pendingMarks, markStop) && session.awaitTemp(markStop)
}

// StopReady reports whether no stop mark waits for its temperature any more.
func (session *Session) StopReady() bool {
	return !slices.Contains(session.pendingMarks, markStop)
}

// takeTemp is, once the awaited ADC temperature came or tempWait passed (or
// a reading came unasked), the temperature for this sample (NaN when none
// came), with the marks that waited for it; due is false while waiting.
func (session *Session) takeTemp(now time.Time) (temp float64, marks, flags []string, due bool) {
	timedOut := !session.tempRequested.IsZero() && now.Sub(session.tempRequested) >= tempWait
	if math.IsNaN(session.tempReading) && !timedOut {
		return math.NaN(), nil, nil, false
	}
	temp, marks, flags = session.tempReading, session.pendingMarks, session.pendingFlags
	session.tempReading, session.pendingMarks, session.pendingFlags = math.NaN(), nil, nil
	session.tempRequested = time.Time{}
	return temp, marks, flags, true
}

// SetRTD takes a mainboard RTD reading, which the ESP32-C6 sends just before
// the sample it belongs to: it goes in that sample's rtd_C cell. With a fault
// (status other than "00") the cell stays empty and a "# rtd_fault,<status>"
// comment line marks the place in the raw file.
func (session *Session) SetRTD(temp float64, fault string) {
	value := fmt.Sprintf("%.2f", temp)
	session.RTD = rtdText(value, fault)
	if fault != "00" {
		if session.rawWriter != nil {
			fmt.Fprintf(session.rawWriter, "# rtd_fault,%s\n", fault)
		}
		return
	}
	session.pendingRTD = value
}

// s9705Reading is an S9705 count waiting for the sample it belongs to.
type s9705Reading struct {
	sample uint64
	count  uint32
}

// SetS9705Count takes the S9705 edge count the ESP32-C6 sends just before
// sample n: it goes in that sample's s9705_count cell and into S9705.
func (session *Session) SetS9705Count(sample uint64, count uint32) {
	session.pendingCount = &s9705Reading{sample: sample, count: count}
}

// takeS9705Count returns the cell text and the count from the session start
// for sample n, from the pending reading if it is for n; else "" and NaN.
// The board's 32-bit count is added up modulo 2^32, so its wrap does not
// show; after a restart of the stream the total continues from where it was.
func (session *Session) takeS9705Count(sample uint64, restarted bool) (string, float64) {
	pending := session.pendingCount
	session.pendingCount = nil
	if restarted {
		session.haveCount = false
	}
	if pending == nil || pending.sample != sample {
		return "", math.NaN()
	}
	return strconv.FormatUint(uint64(pending.count), 10), session.addS9705Count(pending.count)
}

// addS9705Count adds the board's 32-bit count to the total from the session
// start, modulo 2^32 so its wrap does not show, and returns the total.
func (session *Session) addS9705Count(count uint32) float64 {
	if session.haveCount {
		session.countTotal += uint64(count - session.lastCount)
	}
	session.lastCount, session.haveCount = count, true
	return float64(session.countTotal)
}

// S9705Hz is the session's S9705 frequency between samples from and to (see
// s9705Frequency).
func (session *Session) S9705Hz(from, to int) float64 {
	return s9705Frequency(session.S9705, from, to)
}

// AddSample stores conversion n from the Pico. When the Pico restarted
// streaming (n back near 0) the session index continues after the wall-clock
// time that passed, so the time axis stays true. adcFlag ("-", "T" DRDY
// timeout or "G" gap, from the Pico) is only recorded in the raw file, as is
// an RTD reading that arrived just before this sample. "X" (no light
// detector, ESP32-C6) makes the sample missing, with code and fA left empty.
func (session *Session) AddSample(sample uint64, code int64, adcFlag string) {
	now := time.Now()
	if session.rebase {
		session.indexOffset, session.rebase = -int64(sample), false
	}
	index := int64(sample) + session.indexOffset
	restarted := index < int64(len(session.Raw))
	if restarted {
		skipped := int64(0)
		if !session.lastSampleWall.IsZero() {
			skipped = max(0, int64(now.Sub(session.lastSampleWall).Seconds()*samplesPerSecond+0.5)-1)
		}
		session.indexOffset = int64(len(session.Raw)) + skipped - int64(sample)
		index = int64(sample) + session.indexOffset
	}
	session.lastSampleWall = now
	for int64(len(session.Raw)) < index {
		session.Raw = append(session.Raw, math.NaN())
		session.S9705 = append(session.S9705, math.NaN())
	}
	femtoamps := float64(code) * femtoampsPerCode
	codeField, currentField := strconv.FormatInt(code, 10), fmt.Sprintf("%.4f", femtoamps)
	if adcFlag == "X" {
		femtoamps, codeField, currentField = math.NaN(), "", ""
	}
	session.Raw = append(session.Raw, femtoamps)
	session.markLED(int(index))
	countField, count := session.takeS9705Count(sample, restarted)
	session.S9705 = append(session.S9705, count)

	// The first sample after an ADC temperature reading (or after tempWait
	// without the one awaited) carries it, with the flags and marks that
	// waited for it; flags share one entry, their texts joined with "; "
	flagField, tempField := "", ""
	if temp, marks, flags, due := session.takeTemp(now); due {
		if !math.IsNaN(temp) {
			tempField = fmt.Sprintf("%.2f", temp)
		}
		if flags != nil {
			flagText := strings.Join(flags, "; ")
			session.Flags = append(session.Flags, UserFlag{Index: int(index), Text: flagText, TempC: temp})
			flagField = csvText(flagText)
		}
		if marks == nil && flags == nil {
			marks = []string{""}
		}
		for _, label := range marks {
			session.TempMarks = append(session.TempMarks, UserFlag{Index: int(index), Text: label, TempC: temp})
		}
	}
	if session.rawWriter != nil {
		fmt.Fprintf(session.rawWriter, "%d,%.2f,%s,%s,%s,%s,%s,%s,%s,%s\n", index, float64(index)/samplesPerSecond,
			codeField, currentField, adcFlag, session.pendingRTD, tempField, countField, flagField, session.LED)
		if now.Sub(session.lastFlush) >= time.Second {
			session.writeFailure(session.rawWriter.Flush())
			session.lastFlush = now
		}
	}
	session.pendingRTD = ""
}

// AddFlag marks a user event while acquiring and reports whether its ADC
// temperature has to be asked for. The first sample after the reading (or
// after tempWait without it) carries text in the raw file's flag column, the
// temperature in adc_temp_C, and both on the graph; flags added before that
// sample share it, joined with "; ".
func (session *Session) AddFlag(text string) bool {
	if !session.Active {
		return false
	}
	session.pendingFlags = append(session.pendingFlags, text)
	return session.startTempWait()
}

// AddEvent stores a detected event and writes it to the raw file as
// "# event,<signal>,<type>,<start n>,<mid n>,<end n>,<from>,<to>,<rate per s>,<score>"
// (score empty when unclassified). The event is known only once the new
// level is stable, so the line follows later rows than its samples.
func (session *Session) AddEvent(event DetectedEvent) {
	session.Events = append(session.Events, event)
	if session.rawWriter == nil {
		return
	}
	score := ""
	if !math.IsNaN(event.Score) {
		score = fmt.Sprintf("%.3f", event.Score)
	}
	fmt.Fprintf(session.rawWriter, "# event,%s,%s,%d,%d,%d,%.4f,%.4f,%.6g,%s\n", event.Signal, csvText(event.Type),
		event.Start, event.Mid, event.End, event.From, event.To, event.RatePerSecond, score)
}

// AddShapeEvent stores a detected shape and writes it to the raw file as
// "# shape,<signal>,<type>,<start n>,<end n>,<correlation>,<stretch>". The
// shape is known only after it ends, so the line follows later rows than
// its samples.
func (session *Session) AddShapeEvent(event ShapeEvent) {
	session.ShapeEvents = append(session.ShapeEvents, event)
	if session.rawWriter == nil {
		return
	}
	fmt.Fprintf(session.rawWriter, "# shape,%s,%s,%d,%d,%.4f,%.3f\n", event.Signal, csvText(event.Type),
		event.Start, event.End, event.Score, event.Stretch)
}

// MarkCycle records a heater cycle's start (at the next sample) in
// CycleStarts and the raw file as "# cycle,start,<n>", or its end as
// "# cycle,end,<n>,<reason>".
func (session *Session) MarkCycle(start bool, reason string) {
	index := len(session.Raw)
	if start {
		session.CycleStarts = append(session.CycleStarts, index)
	}
	if session.rawWriter == nil {
		return
	}
	if start {
		fmt.Fprintf(session.rawWriter, "# cycle,start,%d\n", index)
		return
	}
	fmt.Fprintf(session.rawWriter, "# cycle,end,%d,%s\n", index, csvText(reason))
}

// CycleStartBefore is the latest cycle start at or before sample index,
// or 0 (the session start) without one.
func (session *Session) CycleStartBefore(index int) int {
	latest := 0
	for _, start := range session.CycleStarts {
		if start <= index {
			latest = start
		}
	}
	return latest
}

// StartTimed begins a timed average with the next sample.
func (session *Session) StartTimed(lengthSeconds float64) {
	session.StartTimedAt(len(session.Raw), lengthSeconds, "")
}

// StartTimedAt begins a timed average at sample index start, which may lie
// in the recent past (an automatic read that follows the previous one with
// no break); its clock time is counted back from now. note pre-fills the
// result's note.
func (session *Session) StartTimedAt(start int, lengthSeconds float64, note string) {
	behind := time.Duration(float64(len(session.Raw)-start) / samplesPerSecond * float64(time.Second))
	session.Pending = &TimedResult{
		Number:        len(session.Timed) + 1,
		StartClock:    time.Now().Add(-behind).Format("2006-01-02 15:04:05"),
		StartIndex:    start,
		EndIndex:      start + secondsToSamples(lengthSeconds),
		LengthSeconds: lengthSeconds,
		Note:          note,
	}
}

// UpdateTimed finishes the pending timed average once all its samples are in
// and the processed values over it are final (no longer provisional).
func (session *Session) UpdateTimed(processor *Processor, settings ProcessingSettings) {
	pending := session.Pending
	if pending == nil || len(session.Raw) < pending.EndIndex ||
		processor.ProvisionalFrom(settings) < pending.EndIndex {
		return
	}
	result := processor.result
	window := pending.EndIndex
	for index := pending.StartIndex; index < window; index++ {
		switch {
		case math.IsNaN(session.Raw[index]):
			pending.Missing++
		case result.rejected[index]:
			pending.Rejected++
		}
	}
	var count int
	pending.MeanKept, pending.SdKept, count = meanAndSd(result.kept[pending.StartIndex:window])
	pending.Used = count
	pending.MeanProcessed, pending.SdProcessed, _ = meanAndSd(result.processed[pending.StartIndex:window])
	pending.S9705Hz = session.S9705Hz(pending.StartIndex-1, window-1)
	pending.Processing = settings.describe()
	session.Timed = append(session.Timed, *pending)
	session.Pending = nil
	session.saveTimed(session.Timed[len(session.Timed)-1])
}

// meanAndSd returns the mean, the sample sd and the count of the non-NaN values.
func meanAndSd(values []float64) (mean, sd float64, count int) {
	sum := 0.0
	for _, value := range values {
		if !math.IsNaN(value) {
			sum += value
			count++
		}
	}
	if count == 0 {
		return math.NaN(), math.NaN(), 0
	}
	mean = sum / float64(count)
	if count < 2 {
		return mean, math.NaN(), count
	}
	squares := 0.0
	for _, value := range values {
		if !math.IsNaN(value) {
			squares += (value - mean) * (value - mean)
		}
	}
	return mean, math.Sqrt(squares / float64(count-1)), count
}

// csvNumber formats a CSV value, empty for NaN.
func csvNumber(value float64, decimals int) string {
	if math.IsNaN(value) {
		return ""
	}
	return fmt.Sprintf("%.*f", decimals, value)
}

// saveTimed appends one result to the session's timed CSV, creating it with
// its header at the first result.
func (session *Session) saveTimed(result TimedResult) {
	if session.timedFile == nil {
		if session.directory == "" || session.FileError != "" {
			return
		}
		file, name, err := createExclusive(session.directory, "timed", session.StartTime, session.TestName)
		if err != nil {
			session.writeFailure(fmt.Errorf("cannot create the timed file: %w", err))
			return
		}
		session.timedFile, session.TimedName = file, name
		session.writeFailure(session.writeTimedHeader(file))
	}
	session.writeFailure(writeTimedRow(session.timedFile, result))
	session.writeFailure(session.timedFile.Sync())
}

// writeTimedHeader writes the comment lines (with any added by
// AddTimedComment) and the column names.
func (session *Session) writeTimedHeader(file *os.File) error {
	comments := ""
	for _, comment := range session.timedComments {
		comments += comment + "\n"
	}
	_, err := fmt.Fprintf(file, "# CATEM universal timed average\n# session_start,%s\n# test,%s\n# raw_file,%s\n"+
		"# temp_start_C,%s\n# fa_per_code,%.9f\n%s"+
		"# kept = raw samples left after rejection; filtered = after the whole filter chain\n"+
		"number,start,start_s,len_s,mean_kept_fA,sd_kept_fA,used,rejected,missing,"+
		"mean_filtered_fA,sd_filtered_fA,s9705_hz,processing,note\n",
		session.StartTime.Format("2006-01-02 15:04:05"), session.TestName, session.RawName,
		csvNumber(session.TempC, 2), femtoampsPerCode, comments)
	return err
}

// AddTimedComment adds a "# ..." line to the timed CSV header; when the file
// already exists it is rewritten so the header has the line too.
func (session *Session) AddTimedComment(comment string) {
	session.timedComments = append(session.timedComments, comment)
	session.rewriteTimed("cannot add to the timed file")
}

// writeTimedRow writes one result line.
func writeTimedRow(file *os.File, result TimedResult) error {
	_, err := fmt.Fprintf(file, "%d,%s,%.2f,%g,%s,%s,%d,%d,%d,%s,%s,%s,%s,%s\n",
		result.Number, result.StartClock, float64(result.StartIndex)/samplesPerSecond, result.LengthSeconds,
		csvNumber(result.MeanKept, 4), csvNumber(result.SdKept, 4), result.Used, result.Rejected, result.Missing,
		csvNumber(result.MeanProcessed, 4), csvNumber(result.SdProcessed, 4), csvNumber(result.S9705Hz, 4),
		csvText(result.Processing), csvText(result.Note))
	return err
}

// csvText quotes a text field, doubling any quotes inside it.
func csvText(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

// SetNote changes the note of result number index and, when the timed CSV
// exists, rewrites it so the file has the note too.
func (session *Session) SetNote(index int, note string) {
	if index < 0 || index >= len(session.Timed) || session.Timed[index].Note == note {
		return
	}
	session.Timed[index].Note = note
	session.rewriteTimed("cannot save the note")
}

// rewriteTimed rewrites the timed CSV, when it exists, from the header and
// every result. The new file is written next to the old one and then
// renamed over it, so a failure never leaves a half-written file; failure
// starts the error kept for the status line.
func (session *Session) rewriteTimed(failure string) {
	if session.TimedName == "" {
		return
	}
	finalPath := filepath.Join(session.directory, session.TimedName)
	temporaryPath := finalPath + ".tmp"
	file, err := os.Create(temporaryPath)
	if err != nil {
		session.writeFailure(fmt.Errorf("%s: %w", failure, err))
		return
	}
	err = session.writeTimedHeader(file)
	for _, result := range session.Timed {
		if err == nil {
			err = writeTimedRow(file, result)
		}
	}
	if err == nil {
		err = file.Sync()
	}
	file.Close()
	if err == nil {
		if session.timedFile != nil {
			session.timedFile.Close()
			session.timedFile = nil
		}
		err = os.Rename(temporaryPath, finalPath)
	}
	if err != nil {
		os.Remove(temporaryPath)
		session.writeFailure(fmt.Errorf("%s: %w", failure, err))
	}

	// While acquiring, later results are appended to the rewritten file
	if session.Active && session.FileError == "" {
		session.timedFile, err = os.OpenFile(finalPath, os.O_WRONLY|os.O_APPEND, 0o644)
		session.writeFailure(err)
	}
}
