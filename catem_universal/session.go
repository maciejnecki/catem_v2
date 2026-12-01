package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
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

// UserFlag is an event the user marked: its text and the session sample that
// carries it.
type UserFlag struct {
	Index int
	Text  string
}

// Session is one acquisition from Start to Stop: every conversion in fA,
// indexed from the session start (NaN = missing), its raw CSV, the user
// flags and the timed averages with their CSV. TestName is part of both file
// names. OpenedPath is set when the session is a saved raw CSV opened for
// review rather than an acquisition. RTD is the latest mainboard RTD reading
// as shown on screen (ESP32-C6 only; empty without one). S9705 holds the
// S9705 edge count at every sample, counted from the session start (NaN =
// none; ESP32-C6 only).
type Session struct {
	Active     bool
	StartTime  time.Time
	TestName   string
	Raw        []float64
	TempC      float64
	Gaps       uint64
	Timeouts   uint64
	Dropped    uint64
	RawName    string
	TimedName  string
	FileError  string
	Timed      []TimedResult
	Pending    *TimedResult
	Flags      []UserFlag
	OpenedPath string
	RTD        string
	S9705      []float64

	directory      string
	pendingFlags   []string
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
	*session = Session{directory: directory, StartTime: time.Now(), TestName: testName, TempC: math.NaN()}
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
		"n,t_s,code,fA,adc_flag,rtd_C,s9705_count,flag\n", session.StartTime.Format("2006-01-02 15:04:05"), testName, femtoampsPerCode)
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
		session.SetTemp(temp)
	}
	session.RTD = rtd
	return nil
}

// Stop ends the session and closes its files; the data stays for viewing.
func (session *Session) Stop() {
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

// SetTemp records the board temperature the Pico reports when streaming starts.
func (session *Session) SetTemp(temp float64) {
	if math.IsNaN(session.TempC) {
		session.TempC = temp
	}
	if session.rawWriter != nil {
		fmt.Fprintf(session.rawWriter, "# temp_C,%.2f\n", temp)
	}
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
	if session.haveCount {
		session.countTotal += uint64(pending.count - session.lastCount)
	}
	session.lastCount, session.haveCount = pending.count, true
	return strconv.FormatUint(uint64(pending.count), 10), float64(session.countTotal)
}

// S9705Hz is the S9705 frequency between samples from and to: the edges
// between the first and the last count in that range over the time between
// them; NaN with fewer than two counts.
func (session *Session) S9705Hz(from, to int) float64 {
	from, to = max(from, 0), min(to, len(session.S9705)-1)
	first, last := -1, -1
	for index := from; index <= to; index++ {
		if !math.IsNaN(session.S9705[index]) {
			if first < 0 {
				first = index
			}
			last = index
		}
	}
	if first < 0 || last == first {
		return math.NaN()
	}
	return (session.S9705[last] - session.S9705[first]) / (float64(last-first) / samplesPerSecond)
}

// AddSample stores conversion n from the Pico. When the Pico restarted
// streaming (n back near 0) the session index continues after the wall-clock
// time that passed, so the time axis stays true. adcFlag ("-", "T" DRDY
// timeout or "G" gap, from the Pico) is only recorded in the raw file, as is
// an RTD reading that arrived just before this sample.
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
	session.Raw = append(session.Raw, femtoamps)
	countField, count := session.takeS9705Count(sample, restarted)
	session.S9705 = append(session.S9705, count)

	// The first sample after one or more flags carries their text
	flagField := ""
	if session.pendingFlags != nil {
		flagText := strings.Join(session.pendingFlags, "; ")
		session.Flags = append(session.Flags, UserFlag{Index: int(index), Text: flagText})
		session.pendingFlags = nil
		flagField = csvText(flagText)
	}
	if session.rawWriter != nil {
		fmt.Fprintf(session.rawWriter, "%d,%.2f,%d,%.4f,%s,%s,%s,%s\n", index, float64(index)/samplesPerSecond,
			code, femtoamps, adcFlag, session.pendingRTD, countField, flagField)
		if now.Sub(session.lastFlush) >= time.Second {
			session.writeFailure(session.rawWriter.Flush())
			session.lastFlush = now
		}
	}
	session.pendingRTD = ""
}

// AddFlag marks a user event while acquiring. The next sample carries text
// in the raw file's flag column and on the graph; flags added before that
// sample share it, joined with "; ".
func (session *Session) AddFlag(text string) {
	if session.Active {
		session.pendingFlags = append(session.pendingFlags, text)
	}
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
		"# kept = raw samples left after rejection; processed = after the whole processing chain\n"+
		"number,start,start_s,len_s,mean_kept_fA,sd_kept_fA,used,rejected,missing,"+
		"mean_processed_fA,sd_processed_fA,s9705_hz,processing,note\n",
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
