package main

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tinygo.org/x/bluetooth"
)

// Bluetooth LE link to an ESP32-C6 CATEM board. Its Nordic UART Service
// style GATT service (esp_firmware/main/ble_link.h) carries the same text
// lines as USB: commands are written to RX, lines arrive as TX notifications.
var (
	bluetoothServiceUUID = mustParseUUID("6e400001-b5a3-f393-e0a9-e50e24dcca9e")
	bluetoothRxUUID      = mustParseUUID("6e400002-b5a3-f393-e0a9-e50e24dcca9e")
	bluetoothTxUUID      = mustParseUUID("6e400003-b5a3-f393-e0a9-e50e24dcca9e")
)

// The boards advertise as "CATEM-xxxx"; a search lasts bluetoothScanTime.
// Reads return empty after bluetoothReadTimeout so the serve loop can check
// for commands, as with the serial port's read timeout. Commands are written
// in pieces that fit the smallest Bluetooth packet.
const (
	bluetoothNamePrefix  = "CATEM-"
	bluetoothScanTime    = 10 * time.Second
	bluetoothReadTimeout = 100 * time.Millisecond
	bluetoothWriteChunk  = 20
)

var (
	errNoBoard         = errors.New("no CATEM board found")
	errBluetoothClosed = errors.New("bluetooth link closed")
)

// The adapter is turned on once, at the first search; the link in use is
// closed when the adapter reports a disconnection.
var (
	bluetoothEnable      sync.Once
	bluetoothEnableError error
	currentBluetoothLink atomic.Pointer[bluetoothLink]
)

func mustParseUUID(text string) bluetooth.UUID {
	uuid, err := bluetooth.ParseUUID(text)
	if err != nil {
		panic(err)
	}
	return uuid
}

// bluetoothLink is a connected board as a byte stream (io.ReadWriteCloser):
// the TX notifications queue in incoming, and writes go to RX.
type bluetoothLink struct {
	name      string
	device    bluetooth.Device
	rx        bluetooth.DeviceCharacteristic
	incoming  chan []byte
	pending   []byte
	closed    chan struct{}
	closeOnce sync.Once
}

// enableBluetooth turns the adapter on and watches for disconnections.
func enableBluetooth() error {
	bluetoothEnable.Do(func() {
		adapter := bluetooth.DefaultAdapter
		bluetoothEnableError = adapter.Enable()
		adapter.SetConnectionStateHandler(func(device bluetooth.Device, state bluetooth.ConnectionState) {
			if link := currentBluetoothLink.Load(); link != nil && !state.Connected {
				link.markClosed()
			}
		})
	})
	return bluetoothEnableError
}

// connectBluetooth searches for the first CATEM board, connects to it and
// subscribes to its lines. It returns errNoBoard when none answers within
// bluetoothScanTime.
func connectBluetooth() (*bluetoothLink, error) {
	if err := enableBluetooth(); err != nil {
		return nil, err
	}
	adapter := bluetooth.DefaultAdapter

	// Search until the first board is seen or the time is up
	found := make(chan bluetooth.ScanResult, 1)
	timer := time.AfterFunc(bluetoothScanTime, func() { adapter.StopScan() })
	err := adapter.Scan(func(adapter *bluetooth.Adapter, result bluetooth.ScanResult) {
		if strings.HasPrefix(result.LocalName(), bluetoothNamePrefix) {
			select {
			case found <- result:
			default:
			}
			adapter.StopScan()
		}
	})
	timer.Stop()
	if err != nil {
		return nil, err
	}
	var result bluetooth.ScanResult
	select {
	case result = <-found:
	default:
		return nil, errNoBoard
	}

	// Connect, then find the service's RX and TX characteristics
	device, err := adapter.Connect(result.Address, bluetooth.ConnectionParams{})
	if err != nil {
		return nil, err
	}
	rx, tx, err := findCharacteristics(device)
	if err != nil {
		device.Disconnect()
		return nil, err
	}
	link := &bluetoothLink{
		name:     result.LocalName(),
		device:   device,
		rx:       rx,
		incoming: make(chan []byte, 256),
		closed:   make(chan struct{}),
	}
	currentBluetoothLink.Store(link)
	if err := tx.EnableNotifications(link.receive); err != nil {
		link.Close()
		return nil, err
	}
	return link, nil
}

// findCharacteristics returns the board's RX and TX characteristics.
func findCharacteristics(device bluetooth.Device) (rx, tx bluetooth.DeviceCharacteristic, err error) {
	services, err := device.DiscoverServices([]bluetooth.UUID{bluetoothServiceUUID})
	if err != nil {
		return rx, tx, err
	}
	if len(services) == 0 {
		return rx, tx, errors.New("the board has no CATEM service")
	}
	characteristics, err := services[0].DiscoverCharacteristics([]bluetooth.UUID{bluetoothRxUUID, bluetoothTxUUID})
	if err != nil {
		return rx, tx, err
	}
	foundRx, foundTx := false, false
	for _, characteristic := range characteristics {
		switch characteristic.UUID() {
		case bluetoothRxUUID:
			rx, foundRx = characteristic, true
		case bluetoothTxUUID:
			tx, foundTx = characteristic, true
		}
	}
	if !foundRx || !foundTx {
		return rx, tx, errors.New("the CATEM service lacks RX or TX")
	}
	return rx, tx, nil
}

// receive queues one notification; the library may reuse its buffer, so
// the bytes are copied.
func (link *bluetoothLink) receive(buffer []byte) {
	data := append([]byte(nil), buffer...)
	select {
	case link.incoming <- data:
	case <-link.closed:
	}
}

// Read returns the next received bytes, nothing after bluetoothReadTimeout,
// or errBluetoothClosed once the link is down.
func (link *bluetoothLink) Read(buffer []byte) (int, error) {
	if len(link.pending) == 0 {
		select {
		case link.pending = <-link.incoming:
		case <-link.closed:
			return 0, errBluetoothClosed
		case <-time.After(bluetoothReadTimeout):
			return 0, nil
		}
	}
	count := copy(buffer, link.pending)
	link.pending = link.pending[count:]
	return count, nil
}

// Write sends command bytes to RX in pieces of bluetoothWriteChunk.
func (link *bluetoothLink) Write(data []byte) (int, error) {
	written := 0
	for written < len(data) {
		end := min(written+bluetoothWriteChunk, len(data))
		if _, err := link.rx.WriteWithoutResponse(data[written:end]); err != nil {
			return written, err
		}
		written = end
	}
	return written, nil
}

// Close disconnects the board.
func (link *bluetoothLink) Close() error {
	link.markClosed()
	currentBluetoothLink.CompareAndSwap(link, nil)
	return link.device.Disconnect()
}

// markClosed ends reading; called by Close and on a disconnection.
func (link *bluetoothLink) markClosed() {
	link.closeOnce.Do(func() { close(link.closed) })
}
