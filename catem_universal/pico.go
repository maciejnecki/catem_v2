package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.bug.st/serial"
	"go.bug.st/serial/enumerator"
)

// sensorVendorIDs are the USB vendor IDs of the sensor boards' serial ports:
// Raspberry Pi (the Pico 2) and Espressif (the ESP32-C6's native USB port).
var sensorVendorIDs = []string{"2E8A", "303A"}

// PicoEvent is one thing heard from the Pico link. Kind is "connected",
// "disconnected", "state", "temp", "rtd", "count", "sample", "status",
// "check" or "error". A "count" event (ESP32-C6 only) has the S9705 edge
// count in Count for the sample in Sample. Flag is the sample's ADC flag: "-" normal, "T" DRDY timeout, "G"
// gap. An "rtd" event (ESP32-C6 mainboard only) has the temperature in Temp,
// the sample it precedes in Sample and the MAX31865 fault status (hex, "00"
// none) in Text.
//
// From the combined heater + optical firmware (CATEM_Heater_Optical,
// version "...+heater") also: "console", every line that is not part of the
// sample stream, in Text, for the Heater tab; "hs", the heater status in
// Heater; "cfg", the heater settings in Config; "cycle", Text "start" or
// "end" with the end's Reason ("complete", "abort", "stop", "fault",
// "refused") and Detail (why it was refused).
type PicoEvent struct {
	Kind     string
	Port     string
	State    string
	Version  string
	Temp     float64
	Sample   uint64
	Code     int64
	Flag     string
	Count    uint32
	Gaps     uint64
	Timeouts uint64
	Dropped  uint64
	Text     string
	Reason   string
	Detail   string
	Heater   HeaterStatus
	Config   BoardConfig
	Outputs  BoardOutputs
	Profiles []BoardProfile
}

// Pico runs the serial link in the background: it finds the Pico, keeps
// reconnecting, turns its lines into events and sends commands. The Pico
// (or the ESP32-C6, which speaks the same protocol) only acquires: "cont"
// streams every conversion as "@v,n,code,flag" until "stop", and "check"
// runs its ADC self-test. With simulation on, a simulated Pico
// (simulation.go) takes the real one's place and real Picos are ignored.
// With Bluetooth on, the first CATEM board found over Bluetooth LE
// (bluetooth.go) is used instead of USB.
type Pico struct {
	mutex      sync.Mutex
	events     []PicoEvent
	commands   chan string
	notify     func()
	simulation atomic.Bool
	bluetooth  atomic.Bool
	paused     atomic.Bool
	usbOpen    atomic.Bool
}

// Pause stops the USB link and keeps it from reconnecting (on) so another
// user, the firmware flasher, can open the port; off resumes it. Pausing
// waits up to wait for the port to be closed and reports whether it was.
func (pico *Pico) Pause(on bool, wait time.Duration) bool {
	pico.paused.Store(on)
	deadline := time.Now().Add(wait)
	for on && pico.usbOpen.Load() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

// SetSimulation turns the simulated Pico on or off; it takes over (or hands
// back) within a second.
func (pico *Pico) SetSimulation(on bool) {
	pico.simulation.Store(on)
}

// SetBluetooth turns the Bluetooth link on (searching for a board) or off
// (back to USB); it takes over within a few seconds.
func (pico *Pico) SetBluetooth(on bool) {
	pico.bluetooth.Store(on)
}

// NewPico starts the link; notify is called (from the link goroutine) after
// new events are queued.
func NewPico(notify func()) *Pico {
	pico := &Pico{commands: make(chan string, 16), notify: notify}
	go pico.run()
	return pico
}

// Send queues a command line for the Pico ("cont", "stop", "state", "check",
// "temp" and the heater's commands); false if the queue was full and the
// command was dropped.
func (pico *Pico) Send(command string) bool {
	select {
	case pico.commands <- command:
		return true
	default:
		return false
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

// run is the connect / read / reconnect loop over USB, or over Bluetooth
// while Bluetooth is on, or the simulated Pico while simulation is on. While
// paused it does nothing.
func (pico *Pico) run() {
	for {
		switch {
		case pico.paused.Load():
			time.Sleep(100 * time.Millisecond)
		case pico.simulation.Load():
			pico.simulate()
		case pico.bluetooth.Load():
			pico.runBluetooth()
		default:
			pico.runUSB()
		}
	}
}

// runUSB connects to the first sensor on USB and serves it until the port
// fails or the link is paused; with none found it waits a second. usbOpen
// tells Pause when the port is free; it is set before paused is checked, so
// a Pause in between is never missed.
func (pico *Pico) runUSB() {
	pico.usbOpen.Store(true)
	if pico.paused.Load() {
		pico.usbOpen.Store(false)
		return
	}
	port, name := pico.connect()
	if port == nil {
		pico.usbOpen.Store(false)
		time.Sleep(time.Second)
		return
	}
	pico.serveConnected(port, name, func() bool {
		return !pico.bluetooth.Load() && !pico.simulation.Load() && !pico.paused.Load()
	})
	pico.usbOpen.Store(false)
}

// runBluetooth connects to the first CATEM board found over Bluetooth and
// serves it until the link drops or Bluetooth is turned off. Errors other
// than finding no board are reported; either way it waits a second.
func (pico *Pico) runBluetooth() {
	link, err := connectBluetooth()
	if err != nil {
		if !errors.Is(err, errNoBoard) {
			pico.push(PicoEvent{Kind: "error", Text: "Bluetooth: " + err.Error()})
		}
		time.Sleep(time.Second)
		return
	}
	event, ok := handshake(link, bluetoothHandshakeTime)
	if !ok {
		link.Close()
		return
	}
	pico.push(event)
	pico.serveConnected(link, "Bluetooth "+link.name, pico.bluetooth.Load)
}

// serveConnected announces a connected link, serves it while wanted reports
// true, then closes it and announces the disconnection.
func (pico *Pico) serveConnected(link io.ReadWriteCloser, name string, wanted func() bool) {
	pico.dropStaleCommands()
	pico.push(PicoEvent{Kind: "connected", Port: name})
	err := pico.serve(link, wanted)
	link.Close()
	pico.push(PicoEvent{Kind: "disconnected", Text: err.Error()})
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

// candidatePorts lists the sensor boards' serial ports (by USB vendor ID). On
// the Mac only the /dev/cu.* call-out devices are used.
func candidatePorts() []string {
	details, err := enumerator.GetDetailedPortsList()
	if err != nil {
		return nil
	}
	var names []string
	for _, detail := range details {
		matchesVendor := func(vendorID string) bool { return strings.EqualFold(detail.VID, vendorID) }
		if !detail.IsUSB || !slices.ContainsFunc(sensorVendorIDs, matchesVendor) {
			continue
		}
		if runtime.GOOS == "darwin" && !strings.HasPrefix(detail.Name, "/dev/cu.") {
			continue
		}
		names = append(names, detail.Name)
	}
	return names
}

// How long a new link has to answer "state": a serial port answers at once,
// a Bluetooth link needs more time for its first packets.
const (
	usbHandshakeTime       = 800 * time.Millisecond
	bluetoothHandshakeTime = 2 * time.Second
)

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
		if event, ok := handshake(port, usbHandshakeTime); ok {
			pico.push(event)
			return port, name
		}
		port.Close()
	}
	return nil, ""
}

// handshake sends "state" and waits up to wait for the @state reply, which
// it returns as an event; false if none came.
func handshake(link io.ReadWriter, wait time.Duration) (PicoEvent, bool) {
	if _, err := link.Write([]byte("\nstate\n")); err != nil {
		return PicoEvent{}, false
	}
	reader := bufio.NewReader(link)
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		line, _ := reader.ReadString('\n')
		if strings.HasPrefix(line, "@state,") {
			return parseState(strings.TrimSpace(line)), true
		}
	}
	return PicoEvent{}, false
}

// errNotWanted ends serving a link the app has switched away from.
var errNotWanted = errors.New("link closed")

// serve reads lines and writes commands until the link fails or wanted
// reports false. Reads return empty after a timeout, so wanted and a failed
// write are checked regularly.
func (pico *Pico) serve(port io.ReadWriter, wanted func() bool) error {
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
		if !wanted() {
			return errNotWanted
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
			if line != "" && !isStreamLine(line) {
				pico.push(PicoEvent{Kind: "console", Text: line})
			}
			if event, ok := parseLine(line); ok {
				pico.push(event)
			}
		}
	}
}

// parseLine turns one Pico line into an event; other lines are ignored.
func parseLine(line string) (PicoEvent, bool) {
	fields := strings.Split(line, ",")
	switch fields[0] {
	case "@v":
		if len(fields) != 4 {
			return PicoEvent{}, false
		}
		sample, errSample := strconv.ParseUint(fields[1], 10, 64)
		code, errCode := strconv.ParseInt(fields[2], 10, 64)
		if errSample != nil || errCode != nil {
			return PicoEvent{}, false
		}
		return PicoEvent{Kind: "sample", Sample: sample, Code: code, Flag: fields[3]}, true
	case "@s":
		if len(fields) != 4 {
			return PicoEvent{}, false
		}
		gaps, _ := strconv.ParseUint(fields[1], 10, 64)
		timeouts, _ := strconv.ParseUint(fields[2], 10, 64)
		dropped, _ := strconv.ParseUint(fields[3], 10, 64)
		return PicoEvent{Kind: "status", Gaps: gaps, Timeouts: timeouts, Dropped: dropped}, true
	case "@check":
		return parseCheck(fields)
	case "@f":
		if len(fields) != 3 {
			return PicoEvent{}, false
		}
		sample, errSample := strconv.ParseUint(fields[1], 10, 64)
		count, errCount := strconv.ParseUint(fields[2], 10, 32)
		if errSample != nil || errCount != nil {
			return PicoEvent{}, false
		}
		return PicoEvent{Kind: "count", Sample: sample, Count: uint32(count)}, true
	case "@rtd":
		if len(fields) != 4 {
			return PicoEvent{}, false
		}
		sample, errSample := strconv.ParseUint(fields[1], 10, 64)
		temp, errTemp := strconv.ParseFloat(fields[2], 64)
		if errSample != nil || errTemp != nil {
			return PicoEvent{}, false
		}
		return PicoEvent{Kind: "rtd", Sample: sample, Temp: temp, Text: fields[3]}, true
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
	case "@hs":
		return parseHeaterStatus(fields)
	case "@cfg":
		return parseBoardConfig(fields)
	case "@cycle":
		return parseCycle(fields)
	case "@out":
		return parseOutputs(fields)
	case "@profiles":
		return parseProfiles(fields)
	}
	return PicoEvent{}, false
}

// isStreamLine reports whether a line belongs to the sample stream (20 per
// second); every other line is shown in the Heater tab's console.
func isStreamLine(line string) bool {
	for _, prefix := range []string{"@v,", "@f,", "@s,", "@rtd,"} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// parseState reads the Pico's mode (idle or cont) and firmware version from
// an @state line; a firmware without a version is older than 2.0.0.
func parseState(line string) PicoEvent {
	fields := strings.Split(line, ",")
	if len(fields) < 2 {
		return PicoEvent{Kind: "error", Text: fmt.Sprintf("unexpected reply %q", line)}
	}
	event := PicoEvent{Kind: "state", State: fields[1]}
	if len(fields) == 3 {
		event.Version = fields[2]
	}
	return event
}

// parseCheck turns the fields of an @check reply (reset registers, setup
// registers, PASS or FAIL, temperature, samples, timeouts, spacing min and
// max in ms, mean and sd in codes; from the ESP32-C6 also the RTD
// temperature and fault status and the S9705 frequency) into one line of
// text for the window.
func parseCheck(fields []string) (PicoEvent, bool) {
	if len(fields) != 11 && len(fields) != 14 {
		return PicoEvent{}, false
	}
	text := fmt.Sprintf("ADC check %s · regs %s (after reset %s) · %s °C · %s samples, %s timeouts, "+
		"dt %s–%s ms · mean %s, sd %s codes", fields[3], fields[2], fields[1], fields[4], fields[5], fields[6],
		fields[7], fields[8], fields[9], fields[10])
	if len(fields) == 14 {
		text += " · mainboard RTD " + rtdText(fields[11], fields[12]) + " · S9705 " + fields[13] + " Hz"
	}
	return PicoEvent{Kind: "check", Text: text}, true
}

// rtdText shows an RTD reading: the temperature, or the fault status when
// the MAX31865 reports one.
func rtdText(temp, fault string) string {
	if fault != "00" {
		return "fault " + fault
	}
	return temp + " °C"
}
