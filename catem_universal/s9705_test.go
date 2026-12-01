package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	for _, want := range []string{"\n0,0.00,1000,35.7389,-,,4294967287,\n", "\n400,20.00,1000,35.7389,-,,,\n"} {
		if !strings.Contains(string(content), want) {
			test.Fatalf("raw file lacks %q", want)
		}
	}
}
