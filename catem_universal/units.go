package main

// Sample rate and code-to-current conversion, the same values as
// apps/catem_core/run.h (RUN_SPS, RUN_VREF_V, RUN_RF_OHM, RUN_FA_PER_CODE).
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
