package main

import "fmt"

// AutoRun is one automatic acquisition: wait for the reading to stay stable
// for SettleSeconds (a moment of instability restarts the wait), then take
// Reads timed averages of LengthSeconds with
// BreakSeconds from the end of one read to the start of the next. Timing
// counts samples, like the timed averages themselves. StopWhenDone (a run
// started from the test-name dialog) ends the acquisition after the last
// read.
type AutoRun struct {
	SettleSeconds float64
	LengthSeconds float64
	BreakSeconds  float64
	Reads         int
	StopWhenDone  bool
	Completed     int

	stableSeen bool
	reading    bool
	nextStart  int
}

// Step advances the run with the session's samples and whether the reading
// is stable now: it starts each read on the session when its start sample
// has arrived, counts it once its result is saved, and returns true when the
// last result is saved.
func (run *AutoRun) Step(session *Session, stable bool) bool {

	// Before the first read, losing stability restarts the wait for it
	if !stable && !run.reading && run.Completed == 0 {
		run.stableSeen = false
	}

	// The settle time starts at a stable reading
	if !run.stableSeen {
		if !stable {
			return false
		}
		run.stableSeen = true
		run.nextStart = len(session.Raw) + delaySamples(run.SettleSeconds)
	}

	// A read in progress counts once its result is saved
	if run.reading {
		if session.Pending != nil {
			return false
		}
		run.reading = false
		run.Completed++
		if run.Completed >= run.Reads {
			return true
		}
	}

	// The next read starts at its start sample, back-dated if that has passed
	if len(session.Raw) >= run.nextStart {
		session.StartTimedAt(run.nextStart, run.LengthSeconds, fmt.Sprintf("auto %d/%d", run.Completed+1, run.Reads))
		run.nextStart = session.Pending.EndIndex + delaySamples(run.BreakSeconds)
		run.reading = true
	}
	return false
}

// delaySamples is a settle or break time in samples, 0 for none.
func delaySamples(seconds float64) int {
	if seconds <= 0 {
		return 0
	}
	return secondsToSamples(seconds)
}

// Status describes the run's current phase for the timed-average card.
func (run *AutoRun) Status(session *Session) string {
	remaining := float64(run.nextStart-len(session.Raw)) / samplesPerSecond
	switch {
	case !run.stableSeen:
		return fmt.Sprintf("Auto: waiting for a stable reading, then %d reads", run.Reads)
	case run.reading:
		return fmt.Sprintf("Auto: read %d / %d", run.Completed+1, run.Reads)
	case run.Completed == 0:
		return fmt.Sprintf("Auto: stable, settling %.1f s more", remaining)
	}
	return fmt.Sprintf("Auto: break, read %d / %d in %.1f s", run.Completed+1, run.Reads, remaining)
}

// HeaderComment is the timed CSV header line recording the run's settings.
func (run *AutoRun) HeaderComment(clock string) string {
	return fmt.Sprintf("# auto_run,%s,settle_s,%g,reads,%d,length_s,%g,break_s,%g,stop_when_done,%t", clock,
		run.SettleSeconds, run.Reads, run.LengthSeconds, run.BreakSeconds, run.StopWhenDone)
}
