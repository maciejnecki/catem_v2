package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// S9705 counts land on the sample they belong to, add up across the
// board's 32-bit wrap and a stream restart, give the frequency between any
// two samples, and fill the raw file's s9705_count cell.
func TestS9705Counts(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory, "s9705"); err != nil {
		test.Fatal(err)
	}

	// 5 Hz: one edge every 4 samples (on 0, 4, ... 396), starting 10 edges
	// below the wrap; 0-396 spans 99 edges in 19.8 s
	count := uint32(math.MaxUint32 - 9)
	for sample := uint64(0); sample < 400; sample++ {
		if sample%4 == 0 {
			count++
		}
		session.SetS9705Count(sample, count)
		session.AddSample(sample, 1000, "-")
	}
	if hz := session.S9705Hz(0, 396); math.Abs(hz-5) > 1e-9 {
		test.Fatalf("frequency %.4f Hz, want 5 Hz", hz)
	}
	if hz := session.S9705Hz(-50, 0); !math.IsNaN(hz) {
		test.Fatalf("one count gave %.4f Hz, want NaN", hz)
	}

	// A count for another sample is not used
	session.SetS9705Count(999, 1)
	session.AddSample(400, 1000, "-")
	if !math.IsNaN(session.S9705[400]) {
		test.Fatal("a count for sample 999 was put on sample 400")
	}

	// After a stream restart the total continues, not jumping by the new count
	before := session.S9705[399]
	session.SetS9705Count(0, 3)
	session.AddSample(0, 1000, "-")
	session.SetS9705Count(1, 4)
	session.AddSample(1, 1000, "-")
	last := len(session.S9705) - 1
	if session.S9705[last-1] != before || session.S9705[last] != before+1 {
		test.Fatalf("after restart %v, %v; want %v, %v", session.S9705[last-1], session.S9705[last], before,
			before+1)
	}
	session.Stop()

	content, err := os.ReadFile(filepath.Join(directory, session.RawName))
	if err != nil {
		test.Fatal(err)
	}
	for _, want := range []string{"\n0,0.00,1000,35.7389,-,,,4294967287,,\n", "\n400,20.00,1000,35.7389,-,,,,,\n"} {
		if !strings.Contains(string(content), want) {
			test.Fatalf("raw file lacks %q", want)
		}
	}
}

// Without the light detector (flag X) a sample is missing, its code and fA
// cells are empty, and its S9705 count is still recorded.
func TestNoDetectorSample(test *testing.T) {
	directory := test.TempDir()
	var session Session
	if err := session.Start(directory, "x"); err != nil {
		test.Fatal(err)
	}
	session.SetS9705Count(0, 1892)
	session.AddSample(0, 0, "X")
	session.Stop()
	if !math.IsNaN(session.Raw[0]) || session.S9705[0] != 0 {
		test.Fatalf("raw %v, S9705 %v; want NaN and a count", session.Raw[0], session.S9705[0])
	}
	content, err := os.ReadFile(filepath.Join(directory, session.RawName))
	if err != nil {
		test.Fatal(err)
	}
	if !strings.Contains(string(content), "\n0,0.00,,,X,,,1892,,\n") {
		test.Fatalf("raw file lacks the X row:\n%s", content)
	}
}

// The graph's frequency trace adds new samples on, agrees with computing
// each point afresh, uses a shorter gate at the start, and starts again for
// another gate.
func TestS9705Trace(test *testing.T) {
	counts := make([]float64, 0, 300)
	var trace s9705Trace
	start := time.Now()
	for index := 0; index < 300; index++ {
		counts = append(counts, float64(index*index))
		if index == 7 {
			counts[index] = math.NaN()
		}
		trace.update(counts, 20, start)
	}
	for index, value := range trace.values {
		want := math.NaN()
		if !math.IsNaN(counts[index]) {
			want = s9705Frequency(counts, index-20, index)
		}
		if value != want && !(math.IsNaN(value) && math.IsNaN(want)) {
			test.Fatalf("point %d is %v, want %v", index, value, want)
		}
	}
	if !trace.found || !math.IsNaN(trace.values[0]) || math.IsNaN(trace.values[5]) {
		test.Fatalf("start of trace %v, found %v", trace.values[:6], trace.found)
	}
	if values := trace.update(counts, 40, start); trace.gate != 40 || values[100] != s9705Frequency(counts, 60, 100) {
		test.Fatal("the trace did not start again for the new gate")
	}
}
