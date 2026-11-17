package main

import (
	"math"
	"sort"
)

// Alignment chooses whether a filter output uses samples on both sides of it
// (centred, zero lag, the newest part is provisional) or only past samples
// (causal, final at once, lags behind steps).
type Alignment string

const (
	AlignCentred Alignment = "centred"
	AlignCausal  Alignment = "causal"
)

// windowBounds returns the half-open sample range [low, high) of the window
// that belongs to output index, clipped to the data. A centred window holds
// samples/2 samples on each side, a causal window ends at index.
func windowBounds(index, length, samples int, alignment Alignment) (low, high int) {
	if alignment == AlignCentred {
		half := samples / 2
		low, high = index-half, index+half+1
	} else {
		low, high = index-samples+1, index+1
	}
	return max(low, 0), min(high, length)
}

// windowReach returns how many samples before and after an output a window
// of this length looks at.
func windowReach(samples int, alignment Alignment) (backward, forward int) {
	if alignment == AlignCentred {
		return samples / 2, samples / 2
	}
	return samples - 1, 0
}

// slideWindow walks a window along the data: it calls add for each sample
// entering the window, remove for each sample leaving it, then emit for the
// output index. Moving mean and moving median share it.
func slideWindow(length, samples int, alignment Alignment, add, remove, emit func(index int)) {
	low, high := 0, 0
	for index := 0; index < length; index++ {
		wantLow, wantHigh := windowBounds(index, length, samples, alignment)
		for high < wantHigh {
			add(high)
			high++
		}
		for low < wantLow {
			remove(low)
			low++
		}
		emit(index)
	}
}

// movingMean is the mean of the received samples in each window; NaN where
// the window holds none.
func movingMean(input []float64, samples int, alignment Alignment) []float64 {
	output := make([]float64, len(input))
	sum, count := 0.0, 0
	slideWindow(len(input), samples, alignment,
		func(index int) {
			if !math.IsNaN(input[index]) {
				sum += input[index]
				count++
			}
		},
		func(index int) {
			if !math.IsNaN(input[index]) {
				sum -= input[index]
				count--
			}
		},
		func(index int) {
			if count > 0 {
				output[index] = sum / float64(count)
			} else {
				output[index] = math.NaN()
			}
		})
	return output
}

// movingMedian is the median of the received samples in each window, kept in
// a sorted slice that is updated as the window slides; NaN where the window
// holds none.
func movingMedian(input []float64, samples int, alignment Alignment) []float64 {
	output := make([]float64, len(input))
	sorted := make([]float64, 0, samples+1)
	slideWindow(len(input), samples, alignment,
		func(index int) {
			value := input[index]
			if math.IsNaN(value) {
				return
			}
			position := sort.SearchFloat64s(sorted, value)
			sorted = append(sorted, 0)
			copy(sorted[position+1:], sorted[position:])
			sorted[position] = value
		},
		func(index int) {
			value := input[index]
			if math.IsNaN(value) {
				return
			}
			position := sort.SearchFloat64s(sorted, value)
			sorted = append(sorted[:position], sorted[position+1:]...)
		},
		func(index int) {
			output[index] = medianOfSorted(sorted)
		})
	return output
}

// medianOfSorted returns the median of an ascending slice, NaN when empty.
func medianOfSorted(sorted []float64) float64 {
	count := len(sorted)
	if count == 0 {
		return math.NaN()
	}
	if count%2 == 1 {
		return sorted[count/2]
	}
	return (sorted[count/2-1] + sorted[count/2]) / 2
}

// blockMean replaces every sample with the mean of its non-overlapping block
// of the given length; NaN for a block with no received samples. Blocks are
// counted from the first sample of the session; origin is the session index
// of input[0].
func blockMean(input []float64, samples, origin int) []float64 {
	output := make([]float64, len(input))
	blockStart := -(origin % samples)
	for ; blockStart < len(input); blockStart += samples {
		blockEnd := min(blockStart+samples, len(input))
		sum, count := 0.0, 0
		for index := max(blockStart, 0); index < blockEnd; index++ {
			if !math.IsNaN(input[index]) {
				sum += input[index]
				count++
			}
		}
		mean := math.NaN()
		if count > 0 {
			mean = sum / float64(count)
		}
		for index := max(blockStart, 0); index < blockEnd; index++ {
			output[index] = mean
		}
	}
	return output
}

// recursiveSection is one stage of a recursive (IIR) filter. settle sets the
// state as if the filter had seen value forever, so a DC signal starts
// without a transient.
type recursiveSection interface {
	settle(value float64)
	step(value float64) float64
}

// firstOrderLowPass is the exponential moving average.
type firstOrderLowPass struct {
	alpha, state float64
}

func (filter *firstOrderLowPass) settle(value float64) {
	filter.state = value
}

func (filter *firstOrderLowPass) step(value float64) float64 {
	filter.state += filter.alpha * (value - filter.state)
	return filter.state
}

// newExponential returns an EMA with time constant tauSeconds.
func newExponential(tauSeconds float64) []recursiveSection {
	alpha := 1 - math.Exp(-1/(tauSeconds*samplesPerSecond))
	return []recursiveSection{&firstOrderLowPass{alpha: alpha}}
}

// biquadSection is a second-order section in transposed direct form II,
// coefficients normalised so that a0 = 1.
type biquadSection struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

func (section *biquadSection) settle(value float64) {
	section.z2 = (section.b2 - section.a2) * value
	section.z1 = (section.b1-section.a1)*value + section.z2
}

func (section *biquadSection) step(value float64) float64 {
	output := section.b0*value + section.z1
	section.z1 = section.b1*value - section.a1*output + section.z2
	section.z2 = section.b2*value - section.a2*output
	return output
}

// newButterworth returns an even-order Butterworth low-pass as a cascade of
// order/2 biquads (bilinear transform, RBJ low-pass sections with the
// Butterworth pole Q values). The cutoff is kept below the Nyquist frequency.
func newButterworth(cutoffHz float64, order int) []recursiveSection {
	cutoffHz = math.Min(cutoffHz, 0.475*samplesPerSecond)
	omega := 2 * math.Pi * cutoffHz / samplesPerSecond
	cosine, sine := math.Cos(omega), math.Sin(omega)
	sections := make([]recursiveSection, 0, order/2)
	for pair := 0; pair < order/2; pair++ {
		theta := math.Pi * float64(2*pair+1) / float64(2*order)
		quality := 1 / (2 * math.Cos(theta))
		alpha := sine / (2 * quality)
		a0 := 1 + alpha
		sections = append(sections, &biquadSection{
			b0: (1 - cosine) / 2 / a0,
			b1: (1 - cosine) / a0,
			b2: (1 - cosine) / 2 / a0,
			a1: -2 * cosine / a0,
			a2: (1 - alpha) / a0,
		})
	}
	return sections
}

// runRecursive applies a recursive filter. Missing samples stay NaN in the
// output and leave the state unchanged. Centred alignment runs the filter
// forward and then backward (zero phase, the response is applied twice).
func runRecursive(input []float64, newCascade func() []recursiveSection, alignment Alignment) []float64 {
	output := passForward(input, newCascade())
	if alignment == AlignCentred {
		reverse(output)
		output = passForward(output, newCascade())
		reverse(output)
	}
	return output
}

// passForward runs the cascade once over values, settling it on the first
// received sample.
func passForward(values []float64, cascade []recursiveSection) []float64 {
	output := make([]float64, len(values))
	started := false
	for index, value := range values {
		if math.IsNaN(value) {
			output[index] = math.NaN()
			continue
		}
		if !started {
			for _, section := range cascade {
				section.settle(value)
			}
			started = true
		}
		for _, section := range cascade {
			value = section.step(value)
		}
		output[index] = value
	}
	return output
}

// reverse reverses values in place.
func reverse(values []float64) {
	for left, right := 0, len(values)-1; left < right; left, right = left+1, right-1 {
		values[left], values[right] = values[right], values[left]
	}
}

// savitzkyGolay fits a polynomial of polyOrder to each window by least
// squares and takes its value at the output sample. Full windows without
// missing samples use precomputed weights; windows cut by the data edge or
// by missing samples are fitted to the samples they hold, with the order
// lowered when there are too few.
func savitzkyGolay(input []float64, samples, polyOrder int, alignment Alignment) []float64 {
	output := make([]float64, len(input))
	fullLength := samples
	if alignment == AlignCentred {
		fullLength = samples/2*2 + 1
	}
	fullPositions := make([]float64, fullLength)
	for slot := range fullPositions {
		if alignment == AlignCentred {
			fullPositions[slot] = float64(slot - samples/2)
		} else {
			fullPositions[slot] = float64(slot - fullLength + 1)
		}
	}
	fullWeights := polynomialWeights(fullPositions, min(polyOrder, fullLength-1))

	positions := make([]float64, 0, fullLength)
	values := make([]float64, 0, fullLength)
	for index := range input {
		low, high := windowBounds(index, len(input), samples, alignment)
		positions, values = positions[:0], values[:0]
		for other := low; other < high; other++ {
			if !math.IsNaN(input[other]) {
				positions = append(positions, float64(other-index))
				values = append(values, input[other])
			}
		}
		weights := fullWeights
		if len(values) == 0 {
			output[index] = math.NaN()
			continue
		}
		if len(values) != fullLength {
			weights = polynomialWeights(positions, min(polyOrder, len(values)-1))
		}
		sum := 0.0
		for slot, value := range values {
			sum += weights[slot] * value
		}
		output[index] = sum
	}
	return output
}

// polynomialWeights returns the weights w such that sum(w[j] * y[j]) is the
// value at position 0 of the least-squares polynomial of the given order
// through the points (positions[j], y[j]). Positions are scaled to [-1, 1]
// for a well-conditioned solve.
func polynomialWeights(positions []float64, order int) []float64 {
	scale := 1.0
	for _, position := range positions {
		scale = math.Max(scale, math.Abs(position))
	}
	size := order + 1

	// Normal equations M c = e0, M[a][b] = sum of t^(a+b)
	matrix := make([][]float64, size)
	for row := range matrix {
		matrix[row] = make([]float64, size+1)
	}
	for _, position := range positions {
		scaled := position / scale
		power := 1.0
		powers := make([]float64, 2*size-1)
		for exponent := range powers {
			powers[exponent] = power
			power *= scaled
		}
		for row := 0; row < size; row++ {
			for column := 0; column < size; column++ {
				matrix[row][column] += powers[row+column]
			}
		}
	}
	matrix[0][size] = 1
	coefficients, ok := solveLinear(matrix)

	// Weight of each point: the polynomial c evaluated at its scaled position
	weights := make([]float64, len(positions))
	for slot, position := range positions {
		if !ok {
			weights[slot] = 1 / float64(len(positions))
			continue
		}
		scaled, power := position/scale, 1.0
		for _, coefficient := range coefficients {
			weights[slot] += coefficient * power
			power *= scaled
		}
	}
	return weights
}

// solveLinear solves an augmented n x (n+1) system by Gaussian elimination
// with partial pivoting; ok is false when the system is singular.
func solveLinear(matrix [][]float64) (solution []float64, ok bool) {
	size := len(matrix)
	for pivot := 0; pivot < size; pivot++ {
		best := pivot
		for row := pivot + 1; row < size; row++ {
			if math.Abs(matrix[row][pivot]) > math.Abs(matrix[best][pivot]) {
				best = row
			}
		}
		if math.Abs(matrix[best][pivot]) < 1e-12 {
			return nil, false
		}
		matrix[pivot], matrix[best] = matrix[best], matrix[pivot]
		for row := pivot + 1; row < size; row++ {
			factor := matrix[row][pivot] / matrix[pivot][pivot]
			for column := pivot; column <= size; column++ {
				matrix[row][column] -= factor * matrix[pivot][column]
			}
		}
	}
	solution = make([]float64, size)
	for row := size - 1; row >= 0; row-- {
		sum := matrix[row][size]
		for column := row + 1; column < size; column++ {
			sum -= matrix[row][column] * solution[column]
		}
		solution[row] = sum / matrix[row][row]
	}
	return solution, true
}
