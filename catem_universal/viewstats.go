package main

import "math"

// SeriesStats describes one series over a stretch of samples, in fA. Sd is
// the spread of single samples, Sem = Sd / sqrt(Count) how well the mean is
// known, Cv = Sd / |Mean| in percent. Noise is the robustNoise (NaN where it
// is not computed) and DriftPerMinute the slope of a fitted straight line.
type SeriesStats struct {
	Count          int
	Mean           float64
	Sd             float64
	Sem            float64
	Cv             float64
	Min            float64
	Max            float64
	Noise          float64
	DriftPerMinute float64
}

// ViewStats describes the samples the graph shows: Samples in the window,
// how many raw samples are Missing or Rejected, and the statistics of the
// kept raw samples (the graph's Raw trace) and of the processed signal.
type ViewStats struct {
	Samples   int
	Missing   int
	Rejected  int
	Raw       SeriesStats
	Processed SeriesStats
}

// RejectedPercent is the share of the received samples that were rejected.
func (stats ViewStats) RejectedPercent() float64 {
	received := stats.Samples - stats.Missing
	if received <= 0 {
		return math.NaN()
	}
	return 100 * float64(stats.Rejected) / float64(received)
}

// viewStatistics describes the samples [first, last) of the session; the
// noise is only estimated for the kept raw samples, because consecutive
// differences of a filtered signal understate its noise.
func viewStatistics(raw, kept, processed []float64, rejected []bool, first, last int) ViewStats {
	last = min(last, len(raw))
	stats := ViewStats{Samples: max(0, last-first)}
	for index := first; index < last; index++ {
		if math.IsNaN(raw[index]) {
			stats.Missing++
		}
		if index < len(rejected) && rejected[index] {
			stats.Rejected++
		}
	}
	stats.Raw = seriesStatistics(kept, first, last)
	stats.Raw.Noise, _ = robustNoise(kept, first, min(last, len(kept)))
	stats.Processed = seriesStatistics(processed, first, last)
	return stats
}

// seriesStatistics describes the non-NaN values in [first, last) of values
// (the range is cut to the series' length); Noise is left NaN.
func seriesStatistics(values []float64, first, last int) SeriesStats {
	last = min(last, len(values))
	stats := SeriesStats{Min: math.NaN(), Max: math.NaN(), Noise: math.NaN(), Sem: math.NaN(), Cv: math.NaN(),
		DriftPerMinute: math.NaN()}
	if first >= last {
		stats.Mean, stats.Sd = math.NaN(), math.NaN()
		return stats
	}
	stats.Mean, stats.Sd, stats.Count = meanAndSd(values[first:last])
	if stats.Count == 0 {
		return stats
	}

	// Extremes, precision of the mean, relative spread and drift
	stats.Min, stats.Max, _ = seriesExtent(values, first, last)
	stats.Sem = stats.Sd / math.Sqrt(float64(stats.Count))
	if stats.Mean != 0 {
		stats.Cv = 100 * stats.Sd / math.Abs(stats.Mean)
	}
	slope, _ := lineSlope(values, first, last)
	stats.DriftPerMinute = slope * samplesPerSecond * 60
	return stats
}
