package main

import (
	"fmt"
	"testing"
)

// autoBench feeds a session one sample at a time through the real
// processing and timed averages, stepping an AutoRun after each sample.
type autoBench struct {
	session   Session
	processor Processor
	settings  ProcessingSettings
	sample    uint64
}

// feed adds count samples with the given stability and reports whether the
// run finished on one of them.
func (bench *autoBench) feed(test *testing.T, run *AutoRun, count int, stable bool) bool {
	for step := 0; step < count; step++ {
		bench.session.AddSample(bench.sample, 100000, "-")
		bench.sample++
		bench.processor.Update(bench.session.Raw, bench.settings)
		bench.session.UpdateTimed(&bench.processor, bench.settings)
		if run.Step(&bench.session, stable) {
			return true
		}
	}
	return false
}

// An automatic run waits for stability, then the settle time, then takes its
// reads with the break between them (none with a zero break: each read
// starts where the last ended), notes each read and finishes after the last.
func TestAutoRunSequence(test *testing.T) {
	for _, breakSeconds := range []float64{0, 2} {
		bench := autoBench{settings: defaultSettings().Processing}
		if err := bench.session.Start(test.TempDir(), "auto"); err != nil {
			test.Fatal(err)
		}
		run := &AutoRun{SettleSeconds: 3, LengthSeconds: 5, BreakSeconds: breakSeconds, Reads: 3}

		// Unstable: nothing starts
		bench.feed(test, run, 200, false)
		if bench.session.Pending != nil || len(bench.session.Timed) != 0 {
			test.Fatal("a read started before the reading was stable")
		}

		// Stable from the next sample: the first read starts 3 s after it
		stableAt := len(bench.session.Raw) + 1
		finished := bench.feed(test, run, 2000, true)
		bench.session.Stop()
		if !finished || len(bench.session.Timed) != 3 {
			test.Fatalf("break %g s: finished %v with %d results", breakSeconds, finished, len(bench.session.Timed))
		}
		results := bench.session.Timed
		if results[0].StartIndex != stableAt+secondsToSamples(3) {
			test.Fatalf("break %g s: first read at %d, stable at %d", breakSeconds, results[0].StartIndex, stableAt)
		}
		for index, result := range results {
			if result.EndIndex-result.StartIndex != secondsToSamples(5) || result.Note != fmt.Sprintf("auto %d/3", index+1) {
				test.Fatalf("break %g s: read %d spans %d samples, note %q", breakSeconds, index+1,
					result.EndIndex-result.StartIndex, result.Note)
			}
			if index > 0 && result.StartIndex != results[index-1].EndIndex+delaySamples(breakSeconds) {
				test.Fatalf("break %g s: read %d starts at %d, previous ended at %d", breakSeconds, index+1,
					result.StartIndex, results[index-1].EndIndex)
			}
		}
	}
}

// A moment of stability during the settle time is not enough: losing
// stability restarts the settle time, so the first read starts SettleSeconds
// after the reading became stable for good.
func TestAutoRunSettleRestartsWhenUnstable(test *testing.T) {
	bench := autoBench{settings: defaultSettings().Processing}
	if err := bench.session.Start(test.TempDir(), "auto"); err != nil {
		test.Fatal(err)
	}
	run := &AutoRun{SettleSeconds: 3, LengthSeconds: 5, Reads: 1}
	bench.feed(test, run, 100, false)

	// One stable sample, then 2 s unstable: no read may start
	bench.feed(test, run, 1, true)
	bench.feed(test, run, secondsToSamples(2), false)
	bench.feed(test, run, secondsToSamples(4), false)
	if bench.session.Pending != nil || len(bench.session.Timed) != 0 {
		test.Fatal("a read started after a single stable sample")
	}

	// Stable for good: the read starts the settle time after that
	stableAt := len(bench.session.Raw) + 1
	finished := bench.feed(test, run, 1000, true)
	bench.session.Stop()
	if !finished || len(bench.session.Timed) != 1 || bench.session.Timed[0].StartIndex != stableAt+secondsToSamples(3) {
		test.Fatalf("finished %v, results %+v, stable at %d", finished, bench.session.Timed, stableAt)
	}
}
