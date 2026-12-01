package main

import (
	"math"
	"time"
)

// s9705Frequency is the S9705 frequency between samples from and to of
// counts (the edge count at every sample, NaN = none): the edges between the
// first and the last count in that range over the time between them; NaN
// with fewer than two counts.
func s9705Frequency(counts []float64, from, to int) float64 {
	from, to = max(from, 0), min(to, len(counts)-1)
	first, last := -1, -1
	for index := from; index <= to; index++ {
		if !math.IsNaN(counts[index]) {
			if first < 0 {
				first = index
			}
			last = index
		}
	}
	if first < 0 || last == first {
		return math.NaN()
	}
	return (counts[last] - counts[first]) / (float64(last-first) / samplesPerSecond)
}

// s9705Trace is the graph's S9705 frequency at every sample: the edges over
// the trailing gate (shorter at the session start). A value depends only on
// earlier counts, so new samples are added on without recomputing the rest;
// another session or gate starts it again. found reports any value at all.
type s9705Trace struct {
	session time.Time
	gate    int
	values  []float64
	found   bool
}

// update brings the trace up to date with counts and returns it.
func (trace *s9705Trace) update(counts []float64, gate int, session time.Time) []float64 {
	if gate != trace.gate || !session.Equal(trace.session) || len(counts) < len(trace.values) {
		*trace = s9705Trace{session: session, gate: gate}
	}
	for index := len(trace.values); index < len(counts); index++ {
		value := math.NaN()
		if !math.IsNaN(counts[index]) {
			value = s9705Frequency(counts, index-gate, index)
		}
		trace.values = append(trace.values, value)
		trace.found = trace.found || !math.IsNaN(value)
	}
	return trace.values
}
