// Firmware updates for the ESP32-C6 board from the firmware releases of the
// catem_v2 repository (tags fw-vX.Y.Z, asset catem_esp_firmware.bin, checked
// against the release's checksums.txt). When an ESP board connects over USB
// the app looks up the latest firmware release (once per run once found);
// if it is newer than the board's firmware the header offers "Update
// firmware to X". The update pauses the USB link, writes the app image
// through the chip's ROM bootloader (tinygo.org/x/espflasher) and lets the
// link reconnect to the restarted board. Only the app image is written:
// the bootloader, the partition table and NVS (calibration, learned
// models) stay as they are. It is offered only while nothing runs.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/creativeprojects/go-selfupdate"
	"go.bug.st/serial/enumerator"
	"tinygo.org/x/espflasher/pkg/espflasher"
)

// The firmware release asset, where the app image goes in flash, the USB
// vendor ID of the ESP32-C6's native USB port, how long the USB link may
// take to let go of the port and how long a whole flash may take.
const (
	firmwareAsset        = "catem_esp_firmware.bin"
	firmwareAppOffset    = 0x10000
	espressifVendorID    = "303A"
	firmwarePortRelease  = 3 * time.Second
	firmwareFlashTimeout = 2 * time.Minute
)

// firmwareUpdater is the firmware update state: the latest firmware release
// (nil until found) and its version, whether a lookup or a flash is running, the port of a
// flash that failed (flashing again stays possible there even though the
// board may not answer), and the channels the background work reports on.
type firmwareUpdater struct {
	release   *selfupdate.Release
	version   string
	looking   bool
	running   bool
	retryPort string
	checks    chan *selfupdate.Release
	progress  chan string
	results   chan error
}

// newFirmwareUpdater makes the firmware update state with its channels.
func newFirmwareUpdater() firmwareUpdater {
	return firmwareUpdater{
		checks:   make(chan *selfupdate.Release, 1),
		progress: make(chan string, 1),
		results:  make(chan error, 1),
	}
}

// newFirmwareReleaseUpdater reads the GitHub releases that carry the
// firmware asset and checks its download against the release's
// checksums.txt.
func newFirmwareReleaseUpdater() (*selfupdate.Updater, error) {
	source, err := selfupdate.NewGitHubSource(selfupdate.GitHubConfig{})
	if err != nil {
		return nil, err
	}
	return selfupdate.NewUpdater(selfupdate.Config{
		Source:    source,
		Validator: &selfupdate.ChecksumValidator{UniqueFilename: updateChecksums},
		Filters:   []string{"^" + strings.ReplaceAll(firmwareAsset, ".", `\.`) + "$"},
	})
}

// isEspressifPort reports whether a serial port is an ESP32-C6's native USB
// port (by USB vendor ID).
func isEspressifPort(name string) bool {
	details, err := enumerator.GetDetailedPortsList()
	if err != nil {
		return false
	}
	for _, detail := range details {
		if detail.Name == name && detail.IsUSB && strings.EqualFold(detail.VID, espressifVendorID) {
			return true
		}
	}
	return false
}

// firmwareBoardConnected is called on each connection, after the
// handshake's @state has set the board's version: for an ESP board on USB
// it clears a failed flash's retry (the board answers again) and looks up
// the latest firmware release unless it is known already.
func (application *App) firmwareBoardConnected() {
	firmware := &application.firmware
	if !application.connected || application.bluetooth || application.simulating {
		return
	}
	if !isEspressifPort(application.port) {
		return
	}
	firmware.retryPort = ""
	if firmware.release != nil || firmware.looking {
		return
	}
	firmware.looking = true
	checks := firmware.checks
	window := application.window
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
		defer cancel()
		var latest *selfupdate.Release
		if updater, err := newFirmwareReleaseUpdater(); err == nil {
			if release, found, err := updater.DetectLatest(ctx, selfupdate.ParseSlug(updateRepository)); err == nil && found {
				latest = release
			}
		}
		checks <- latest
		window.Invalidate()
	}()
}

// firmwareOffered reports whether the header offers a firmware update: the
// connected ESP board's firmware is older than the latest release, or a
// failed flash can be tried again.
func (application *App) firmwareOffered() bool {
	firmware := &application.firmware
	if firmware.release == nil {
		return false
	}
	if firmware.retryPort != "" {
		return true
	}
	return application.connected && !application.bluetooth && !application.simulating &&
		newerVersion(application.picoVersion, firmware.version)
}

// canUpdateFirmware reports whether the firmware button works now.
func (application *App) canUpdateFirmware() bool {
	return application.firmwareOffered() && !application.firmware.running && application.idleForUpdate()
}

// startFirmwareUpdate downloads the latest firmware and writes it to the
// board in the background; progress and the outcome arrive on the
// firmware channels.
func (application *App) startFirmwareUpdate() {
	if !application.canUpdateFirmware() {
		return
	}
	firmware := &application.firmware
	port := firmware.retryPort
	if port == "" {
		port = application.port
	}
	firmware.running = true
	firmware.retryPort = port
	release, version := firmware.release, firmware.version
	pico := application.pico
	progress, results := firmware.progress, firmware.results
	window := application.window
	application.message = "Downloading firmware " + version + " ..."
	report := func(text string) {
		select {
		case <-progress:
		default:
		}
		progress <- text
		window.Invalidate()
	}
	go func() {
		results <- installFirmware(release, version, port, pico, report)
		window.Invalidate()
	}()
}

// installFirmware downloads the release's app image, pauses the USB link,
// writes the image to the board on port and resumes the link. The flash
// runs in its own goroutine: a board that stops answering can block a
// serial call in the operating system, so the update gives up after
// firmwareFlashTimeout instead of waiting for it.
func installFirmware(release *selfupdate.Release, version, port string, pico *Pico, report func(string)) error {
	image, err := downloadFirmware(release)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer pico.Pause(false, 0)
	if !pico.Pause(true, firmwarePortRelease) {
		return errors.New("the sensor link did not let go of the port")
	}
	flashed := make(chan error, 1)
	go func() {
		flashed <- flashFirmware(port, image, version, report)
	}()
	select {
	case err := <-flashed:
		return err
	case <-time.After(firmwareFlashTimeout):
		return errors.New("the board stopped answering; unplug it, plug it back in and try again")
	}
}

// downloadFirmware fetches the release's app image, checked against
// checksums.txt. The self-updater's download writes to a file, so it goes
// to a temporary folder that is removed afterwards.
func downloadFirmware(release *selfupdate.Release) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), updateDownloadTimeout)
	defer cancel()
	folder, err := os.MkdirTemp("", "catem_firmware")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(folder)
	path := filepath.Join(folder, firmwareAsset)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return nil, err
	}
	updater, err := newFirmwareReleaseUpdater()
	if err != nil {
		return nil, err
	}
	if err := updater.UpdateTo(ctx, release, path); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// flashFirmware resets the board into its ROM bootloader, writes the app
// image (verified by the chip's MD5) and resets it into the new firmware,
// reporting progress in steps of 10 %.
func flashFirmware(port string, image []byte, version string, report func(string)) error {
	report("Firmware " + version + ": connecting to the board's bootloader ...")
	flasher, err := espflasher.New(port, espflasher.DefaultOptions())
	if err != nil {
		return err
	}
	defer flasher.Close()
	lastStep := -1
	progress := func(current, total int) {
		if step := current * 10 / max(total, 1); step != lastStep {
			lastStep = step
			report(fmt.Sprintf("Firmware %s: writing %d %% ...", version, step*10))
		}
	}
	if err := flasher.FlashImage(image, firmwareAppOffset, progress); err != nil {
		return err
	}
	flasher.Reset()
	return nil
}

// receiveFirmware takes the firmware lookup, the flash progress and its
// outcome. A failed lookup is tried again at the next connection. Progress
// still queued when the outcome arrives is dropped so it cannot overwrite it.
func (application *App) receiveFirmware() {
	firmware := &application.firmware
	select {
	case release := <-firmware.checks:
		firmware.looking = false
		firmware.release = release
		if release != nil {
			firmware.version = release.Version()
		}
	case text := <-firmware.progress:
		application.message = text
	case err := <-firmware.results:
		select {
		case <-firmware.progress:
		default:
		}
		firmware.running = false
		version := firmware.version
		if err != nil {
			application.message = "Firmware update failed: " + err.Error()
			return
		}
		firmware.retryPort = ""
		application.message = "Firmware " + version + " is installed; the board restarts and reconnects."
	default:
	}
}
