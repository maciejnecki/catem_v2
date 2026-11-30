package main

// Sample rate (the ADS1220 at 20 SPS) and code-to-current conversion:
// REF3030E at TP3 and Rf1 nominal (Bring-up Ch. 3 and 6).
const (
	samplesPerSecond = 20
	referenceVolts   = 2.998
	feedbackOhms     = 10e9
	microvoltsPerLSB = referenceVolts / 8388608.0 * 1e6
	femtoampsPerCode = microvoltsPerLSB * 1e9 / feedbackOhms
)

// secondsToSamples converts a window length in seconds to a sample count of at least 1.
func secondsToSamples(seconds float64) int {
	count := int(seconds*samplesPerSecond + 0.5)
	if count < 1 {
		return 1
	}
	return count
}
