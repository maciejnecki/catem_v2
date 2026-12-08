package main

import (
	"math"
	"math/rand/v2"
	"time"
)

// simulationPort is the port name the simulated Pico reports.
const simulationPort = "simulation"

// Simulated signal, modelled on the 2026-11-17 bench run: a steady level
// with white noise, a slow downward drift and rare short spikes. An insert
// (a cuvette change) jumps to a new level in the bench range with a
// transient that settles exponentially.
const (
	simulationStartFemtoamps = 38000.0
	simulationNoiseFemtoamps = 10.0
	simulationDriftPerSecond = -1.5
	simulationSpikeChance    = 1.0 / 2000
	simulationSpikeMinimum   = 200.0
	simulationSpikeMaximum   = 900.0
	simulationLevelMinimum   = 35000.0
	simulationLevelMaximum   = 90000.0
	simulationTransientShare = 0.05
	simulationSettleSeconds  = 5.0
	simulationTempC          = 20.7
)

// simulatedSignal generates one simulated conversion per call.
type simulatedSignal struct {
	random      *rand.Rand
	level       float64
	transient   float64
	spikeLeft   int
	spikeHeight float64
}

// newSimulatedSignal starts at the start level; seed fixes the noise.
func newSimulatedSignal(seed uint64) *simulatedSignal {
	return &simulatedSignal{random: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		level: simulationStartFemtoamps}
}

// Insert simulates a cuvette change: a new level, approached from a
// transient above it.
func (signal *simulatedSignal) Insert() {
	signal.level = simulationLevelMinimum + signal.random.Float64()*(simulationLevelMaximum-simulationLevelMinimum)
	signal.transient = simulationTransientShare * signal.level
}

// Next returns the next conversion as an ADC code.
func (signal *simulatedSignal) Next() int64 {
	signal.level += simulationDriftPerSecond / samplesPerSecond
	signal.transient *= math.Exp(-1 / (simulationSettleSeconds * samplesPerSecond))

	// A spike lasts 1-3 samples
	if signal.spikeLeft == 0 && signal.random.Float64() < simulationSpikeChance {
		signal.spikeLeft = 1 + signal.random.IntN(3)
		signal.spikeHeight = simulationSpikeMinimum +
			signal.random.Float64()*(simulationSpikeMaximum-simulationSpikeMinimum)
	}
	spike := 0.0
	if signal.spikeLeft > 0 {
		spike = signal.spikeHeight
		signal.spikeLeft--
	}
	femtoamps := signal.level + signal.transient + spike + signal.random.NormFloat64()*simulationNoiseFemtoamps
	return int64(math.Round(femtoamps / femtoampsPerCode))
}

// simulate stands in for a Pico until simulation is turned off: it answers
// "state", streams on "cont" from sample 0 with the board temperature,
// answers "temp" with it while streaming, stops on "stop", and applies
// "insert" to the signal.
func (pico *Pico) simulate() {
	pico.dropStaleCommands()
	pico.push(PicoEvent{Kind: "connected", Port: simulationPort})
	pico.push(PicoEvent{Kind: "state", State: "idle"})
	signal := newSimulatedSignal(uint64(time.Now().UnixNano()))
	ticker := time.NewTicker(time.Second / samplesPerSecond)
	defer ticker.Stop()
	streaming, sample := false, uint64(0)
	for pico.simulation.Load() {
		select {
		case command := <-pico.commands:
			switch command {
			case "cont":
				streaming, sample = true, 0
				pico.push(PicoEvent{Kind: "temp", Temp: simulationTempC})
			case "temp":
				if streaming {
					pico.push(PicoEvent{Kind: "temp", Temp: simulationTempC})
				} else {
					pico.push(PicoEvent{Kind: "error", Text: "@err,idle"})
				}
			case "stop":
				streaming = false
			case "state":
				state := "idle"
				if streaming {
					state = "cont"
				}
				pico.push(PicoEvent{Kind: "state", State: state})
			case "insert":
				signal.Insert()
			}
		case <-ticker.C:
			if streaming {
				pico.push(PicoEvent{Kind: "sample", Sample: sample, Code: signal.Next(), Flag: "-"})
				sample++
			}
		}
	}
	pico.push(PicoEvent{Kind: "disconnected", Text: "simulation ended"})
}
