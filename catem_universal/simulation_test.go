package main

import (
	"math"
	"os"
	"testing"
)

// The simulated signal has the modelled noise and drift, and an insert
// moves it into the bench range with a transient that settles.
func TestSimulatedSignal(test *testing.T) {
	signal := newSimulatedSignal(1)
	signal.spikeLeft = 0

	// Ten minutes: the fitted slope is the drift, the residual sd the noise (spikes are rare)
	count := 600 * samplesPerSecond
	values := make([]float64, count)
	for index := range values {
		values[index] = float64(signal.Next()) * femtoampsPerCode
	}
	var sumX, sumY, sumXX, sumXY float64
	for index, value := range values {
		x := float64(index) / samplesPerSecond
		sumX, sumY, sumXX, sumXY = sumX+x, sumY+value, sumXX+x*x, sumXY+x*value
	}
	total := float64(count)
	slope := (total*sumXY - sumX*sumY) / (total*sumXX - sumX*sumX)
	intercept := (sumY - slope*sumX) / total
	residuals := make([]float64, 0, count)
	for index, value := range values {
		residual := value - (intercept + slope*float64(index)/samplesPerSecond)
		if math.Abs(residual) < 100 {
			residuals = append(residuals, residual)
		}
	}
	_, noise, _ := meanAndSd(residuals)
	assertClose(test, "drift fA/s", slope, simulationDriftPerSecond, 0.05)
	assertClose(test, "noise sd fA", noise, simulationNoiseFemtoamps, 0.5)

	// Insert: a new level in range, 5 % above it at first, within 1 fA after 60 s
	signal.Insert()
	if signal.level < simulationLevelMinimum || signal.level > simulationLevelMaximum {
		test.Fatalf("level after insert %g out of range", signal.level)
	}
	assertClose(test, "transient share", signal.transient/signal.level, simulationTransientShare, 1e-9)
	for step := 0; step < 60*samplesPerSecond; step++ {
		signal.Next()
	}
	if signal.transient > 1 {
		test.Fatalf("transient %g fA after 60 s", signal.transient)
	}
}

// A session without a data folder (simulation) runs, restarts and stops
// without writing any file.
func TestSessionWithoutFiles(test *testing.T) {
	directory := test.TempDir()
	working, _ := os.Getwd()
	if err := os.Chdir(directory); err != nil {
		test.Fatal(err)
	}
	defer os.Chdir(working)

	var session Session
	if err := session.Start("", "sim"); err != nil {
		test.Fatal(err)
	}
	session.SetTemp(20.7)
	for sample := uint64(0); sample < 10; sample++ {
		session.AddSample(sample, 1000, "-")
	}
	result := TimedResult{Number: 1}
	session.Timed = append(session.Timed, result)
	session.saveTimed(result)
	session.SetNote(0, "note")
	session.AddTimedComment("# auto_run,x")
	if err := session.Restart("", "sim2"); err != nil {
		test.Fatal(err)
	}
	session.AddSample(10, 1000, "-")
	session.Stop()

	entries, _ := os.ReadDir(directory)
	if !session.Active && len(entries) == 0 && session.RawName == "" && session.FileError == "" &&
		len(session.Raw) == 1 {
		return
	}
	test.Fatalf("files %v, raw name %q, error %q, %d samples", entries, session.RawName, session.FileError,
		len(session.Raw))
}
