package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A raw file written by a session reads back with the same samples (missing
// ones as NaN), flags, start and stop temperature marks, test name, start
// time and board temperature.
func TestReadRawTraceRoundTrip(test *testing.T) {
	directory := test.TempDir()
	var written Session
	if err := written.Start(directory, "roundtrip"); err != nil {
		test.Fatal(err)
	}
	written.SetTemp(21.25)
	for sample := uint64(0); sample < 5; sample++ {
		written.AddSample(sample, 1000+int64(sample), "-")
	}
	written.AddFlag(`cuvette "A", inserted`)
	written.SetTemp(21.5)
	written.AddSample(8, 2000, "-")
	written.RequestStop()
	written.SetTemp(21.75)
	written.AddSample(9, 2000, "-")
	written.Stop()

	path := filepath.Join(directory, written.RawName)
	file, err := os.Open(path)
	if err != nil {
		test.Fatal(err)
	}
	defer file.Close()
	read, err := readRawTrace(file, path)
	if err != nil {
		test.Fatal(err)
	}

	// Samples, with the three skipped ones missing
	if len(read.Raw) != len(written.Raw) {
		test.Fatalf("read %d samples, wrote %d", len(read.Raw), len(written.Raw))
	}
	for index, value := range written.Raw {
		if math.IsNaN(value) != math.IsNaN(read.Raw[index]) ||
			(!math.IsNaN(value) && math.Abs(value-read.Raw[index]) > 1e-4) {
			test.Errorf("sample %d: read %v, wrote %v", index, read.Raw[index], value)
		}
	}

	// Flags and the header details
	if len(read.Flags) != 1 || read.Flags[0] != written.Flags[0] {
		test.Errorf("flags: read %v, wrote %v", read.Flags, written.Flags)
	}
	if len(read.TempMarks) != 2 || read.TempMarks[0] != written.TempMarks[0] ||
		read.TempMarks[1] != written.TempMarks[1] {
		test.Errorf("temperature marks: read %v, wrote %v", read.TempMarks, written.TempMarks)
	}
	if read.TestName != "roundtrip" || read.TempC != 21.25 || read.Active ||
		!read.StartTime.Equal(written.StartTime.Truncate(1e9)) {
		test.Errorf("header: test %q temp %v start %v active %v", read.TestName, read.TempC, read.StartTime,
			read.Active)
	}
	if read.OpenedPath != path || read.RawName != written.RawName {
		test.Errorf("names: path %q name %q", read.OpenedPath, read.RawName)
	}
}

// A raw file from before the flag column was added still opens.
func TestReadRawTraceWithoutFlagColumn(test *testing.T) {
	content := "# CATEM universal raw stream\n# start,2026-11-24 11:18:36\n# test,B2\nn,t_s,code,fA\n" +
		"# temp_C,20.47\n0,0.00,1139,40.7067\n1,0.05,1522,54.3947\n"
	read, err := readRawTrace(strings.NewReader(content), "raw_old.csv")
	if err != nil {
		test.Fatal(err)
	}
	if len(read.Raw) != 2 || read.Raw[1] != 54.3947 || len(read.Flags) != 0 || read.TempC != 20.47 {
		test.Errorf("read %v flags %v temp %v", read.Raw, read.Flags, read.TempC)
	}
}

// The S9705 counts are read and added up across the board's 32-bit wrap, a
// missing sample (empty fA, no light detector) opens as NaN, and the graph
// finds an S9705 trace in the opened file.
func TestReadRawTraceS9705(test *testing.T) {
	content := "n,t_s,code,fA,adc_flag,rtd_C,adc_temp_C,s9705_count,flag\n" +
		"0,0.00,,,X,,,4294967290,\n" +
		"1,0.05,,,X,,,,\n" +
		"3,0.15,1139,40.7067,,,,4,\n"
	read, err := readRawTrace(strings.NewReader(content), "raw_s9705.csv")
	if err != nil {
		test.Fatal(err)
	}
	if len(read.Raw) != 4 || !math.IsNaN(read.Raw[0]) || read.Raw[3] != 40.7067 {
		test.Errorf("fA: %v", read.Raw)
	}
	if len(read.S9705) != 4 || read.S9705[0] != 0 || !math.IsNaN(read.S9705[1]) ||
		!math.IsNaN(read.S9705[2]) || read.S9705[3] != 10 {
		test.Errorf("counts: %v", read.S9705)
	}
	var trace s9705Trace
	trace.update(read.S9705, 10, read.StartTime)
	if !trace.found {
		test.Errorf("no S9705 trace in the opened file")
	}
}

// Files that are not raw traces, or whose sample numbers go backwards, are refused.
func TestReadRawTraceRefuses(test *testing.T) {
	cases := map[string]string{
		"timed file":    "number,start,start_s,len_s\n1,2026-11-24 11:18:36,0.00,10\n",
		"no samples":    "n,t_s,code,fA,flag\n",
		"backwards":     "n,t_s,code,fA,flag\n5,0.25,1,0.03,\n5,0.25,1,0.03,\n",
		"bad number":    "n,t_s,code,fA,flag\n0,0.00,1,abc,\n",
		"missing value": "n,t_s,code,fA,flag\n0,0.00\n",
	}
	for name, content := range cases {
		if _, err := readRawTrace(strings.NewReader(content), "file.csv"); err == nil {
			test.Errorf("%s: opened", name)
		}
	}
}
