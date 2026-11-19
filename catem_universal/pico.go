package main

import (
	"bufio"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.bug.st/serial"
	"go.bug.st/serial/enumerator"
)

// picoVendorID is the Raspberry Pi USB vendor ID of the Pico 2's serial port.
const picoVendorID = "2E8A"

// PicoEvent is one thing heard from the Pico link. Kind is "connected",
// "disconnected", "state", "temp", "sample", "status" or "error".
type PicoEvent struct {
	Kind     string
	Port     string
	State    string
	Temp     float64
	Sample   uint64
	Code     int64
	Gaps     uint64
	Timeouts uint64
	Dropped  uint64
	Text     string
}

// Pico runs the serial link in the background: it finds the Pico, keeps
// reconnecting, turns its lines into events and sends commands. The Pico
// only acquires; it is used in its continuous mode ("cont"), which streams
// every conversion as "@v,c,n,code". With simulation on, a simulated Pico
// (simulation.go) takes the real one's place and real Picos are ignored.
type Pico struct {
	mutex      sync.Mutex
	events     []PicoEvent
	commands   chan string
	notify     func()
	simulation atomic.Bool
}

// SetSimulation turns the simulated Pico on or off; it takes over (or hands
// back) within a second.
func (pico *Pico) SetSimulation(on bool) {
	pico.simulation.Store(on)
}

// NewPico starts the link; notify is called (from the link goroutine) after
// new events are queued.
func NewPico(notify func()) *Pico {
	pico := &Pico{commands: make(chan string, 16), notify: notify}
	go pico.run()
	return pico
}

// Send queues a command line for the Pico ("cont", "stop", "state").
func (pico *Pico) Send(command string) {
	select {
	case pico.commands <- command:
	default:
	}
}

// Drain returns and clears the queued events.
func (pico *Pico) Drain() []PicoEvent {
	pico.mutex.Lock()
	defer pico.mutex.Unlock()
	events := pico.events
	pico.events = nil
	return events
}

// push queues one event and wakes the window.
func (pico *Pico) push(event PicoEvent) {
	pico.mutex.Lock()
	pico.events = append(pico.events, event)
	pico.mutex.Unlock()
	pico.notify()
}

// run is the connect / read / reconnect loop, or the simulated Pico while
// simulation is on.
func (pico *Pico) run() {
	for {
		if pico.simulation.Load() {
			pico.simulate()
			continue
		}
		port, name := pico.connect()
		if port == nil {
			time.Sleep(time.Second)
			continue
		}
		pico.dropStaleCommands()
		pico.push(PicoEvent{Kind: "connected", Port: name})
		err := pico.serve(port)
		port.Close()
		pico.push(PicoEvent{Kind: "disconnected", Text: err.Error()})
	}
}

// dropStaleCommands discards commands queued while no Pico was connected;
// the app decides afresh from the @state reply of the new connection.
func (pico *Pico) dropStaleCommands() {
	for {
		select {
		case <-pico.commands:
		default:
			return
		}
	}
}

// candidatePorts lists the Pico's serial ports (by USB vendor ID). On the Mac
// only the /dev/cu.* call-out devices are used.
func candidatePorts() []string {
	details, err := enumerator.GetDetailedPortsList()
	if err != nil {
		return nil
	}
	var names []string
	for _, detail := range details {
		if !detail.IsUSB || !strings.EqualFold(detail.VID, picoVendorID) {
			continue
		}
		if runtime.GOOS == "darwin" && !strings.HasPrefix(detail.Name, "/dev/cu.") {
			continue
		}
		names = append(names, detail.Name)
	}
	return names
}

// connect opens the first candidate port that answers "state" with an
// @state line, and queues that line as an event.
func (pico *Pico) connect() (serial.Port, string) {
	for _, name := range candidatePorts() {
		port, err := serial.Open(name, &serial.Mode{BaudRate: 115200})
		if err != nil {
			continue
		}
		port.SetReadTimeout(100 * time.Millisecond)
		port.ResetInputBuffer()
		if _, err := port.Write([]byte("\nstate\n")); err != nil {
			port.Close()
			continue
		}
		reader := bufio.NewReader(port)
		deadline := time.Now().Add(800 * time.Millisecond)
		for time.Now().Before(deadline) {
			line, _ := reader.ReadString('\n')
			if strings.HasPrefix(line, "@state,") {
				pico.push(parseState(strings.TrimSpace(line)))
				return port, name
			}
		}
		port.Close()
	}
	return nil, ""
}

// serve reads lines and writes commands until the port fails.
func (pico *Pico) serve(port serial.Port) error {
	failed := make(chan error, 1)
	stopWriter := make(chan struct{})
	defer close(stopWriter)

	// Commands are written from their own goroutine so a read never waits on them
	go func() {
		for {
			select {
			case command := <-pico.commands:
				if _, err := port.Write([]byte(command + "\n")); err != nil {
					failed <- err
					return
				}
			case <-stopWriter:
				return
			}
		}
	}()

	// Read loop: a zero-byte read is a timeout; an error ends the connection
	buffer := make([]byte, 4096)
	var pending []byte
	for {
		select {
		case err := <-failed:
			return err
		default:
		}
		count, err := port.Read(buffer)
		if err != nil {
			return err
		}
		pending = append(pending, buffer[:count]...)
		for {
			end := strings.IndexByte(string(pending), '\n')
			if end < 0 {
				break
			}
			line := strings.TrimSpace(string(pending[:end]))
			pending = pending[end+1:]
			if event, ok := parseLine(line); ok {
				pico.push(event)
			}
		}
	}
}

// parseLine turns one Pico line into an event; lines this app does not use
// (the run-mode file lines, @sum, @dump, @check) are ignored.
func parseLine(line string) (PicoEvent, bool) {
	fields := strings.Split(line, ",")
	switch fields[0] {
	case "@v":
		if len(fields) != 4 {
			return PicoEvent{}, false
		}
		sample, errSample := strconv.ParseUint(fields[2], 10, 64)
		code, errCode := strconv.ParseInt(fields[3], 10, 64)
		if errSample != nil || errCode != nil {
			return PicoEvent{}, false
		}
		return PicoEvent{Kind: "sample", Sample: sample, Code: code}, true
	case "@s":
		if len(fields) != 12 {
			return PicoEvent{}, false
		}
		gaps, _ := strconv.ParseUint(fields[7], 10, 64)
		timeouts, _ := strconv.ParseUint(fields[8], 10, 64)
		dropped, _ := strconv.ParseUint(fields[9], 10, 64)
		return PicoEvent{Kind: "status", Gaps: gaps, Timeouts: timeouts, Dropped: dropped}, true
	case "@temp":
		if len(fields) != 2 {
			return PicoEvent{}, false
		}
		temp, err := strconv.ParseFloat(fields[1], 64)
		return PicoEvent{Kind: "temp", Temp: temp}, err == nil
	case "@state":
		return parseState(line), true
	case "@err":
		return PicoEvent{Kind: "error", Text: line}, true
	}
	return PicoEvent{}, false
}

// parseState reads the Pico's mode (idle, cont, run, done) from an @state line.
func parseState(line string) PicoEvent {
	fields := strings.Split(line, ",")
	if len(fields) < 2 {
		return PicoEvent{Kind: "error", Text: fmt.Sprintf("unexpected reply %q", line)}
	}
	return PicoEvent{Kind: "state", State: fields[1]}
}
