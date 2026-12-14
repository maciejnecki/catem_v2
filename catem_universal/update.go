// Self-update from the GitHub releases of the catem_v2 repository. At startup
// the app looks for a release newer than its own version; if there is one the
// header offers "Update to X". The update downloads this platform's binary
// (catem_universal_windows_amd64.exe or catem_universal_darwin_arm64), checks
// it against the release's checksums.txt, puts it in place of the running
// binary and restarts the app. It is offered only while nothing runs: no
// acquisition, auto run or cycle, and the heater idle.
package main

import (
	"context"
	"os"
	"os/exec"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/creativeprojects/go-selfupdate"
)

// appVersion is this build's version, set when building with
// -ldflags "-X main.appVersion=3.1.0". A "dev" build never looks for updates.
var appVersion = "dev"

// Where the releases are, the release asset with every binary's SHA-256, and
// how long the check and the download may take.
const (
	updateRepository      = "maciejnecki/catem_v2"
	updateChecksums       = "checksums.txt"
	updateCheckTimeout    = 15 * time.Second
	updateDownloadTimeout = 5 * time.Minute
)

// appUpdater is the update state: the newer release found at startup (nil
// if none), whether an update is downloading, and the channels the check
// and the download report on.
type appUpdater struct {
	release *selfupdate.Release
	running bool
	checks  chan *selfupdate.Release
	results chan error
}

// newAppUpdater makes the update state with its report channels.
func newAppUpdater() appUpdater {
	return appUpdater{
		checks:  make(chan *selfupdate.Release, 1),
		results: make(chan error, 1),
	}
}

// newerVersion reports whether latest is a newer version than current; false
// when either is not a version number (a "dev" build).
func newerVersion(current, latest string) bool {
	currentVersion, err := semver.NewVersion(current)
	if err != nil {
		return false
	}
	latestVersion, err := semver.NewVersion(latest)
	if err != nil {
		return false
	}
	return latestVersion.GreaterThan(currentVersion)
}

// newReleaseUpdater reads the GitHub releases and checks every download
// against the release's checksums.txt.
func newReleaseUpdater() (*selfupdate.Updater, error) {
	source, err := selfupdate.NewGitHubSource(selfupdate.GitHubConfig{})
	if err != nil {
		return nil, err
	}
	return selfupdate.NewUpdater(selfupdate.Config{
		Source:    source,
		Validator: &selfupdate.ChecksumValidator{UniqueFilename: updateChecksums},
	})
}

// startUpdateCheck looks for a newer release in the background. Without a
// network, or with no newer release, nothing is reported.
func (application *App) startUpdateCheck() {
	if _, err := semver.NewVersion(appVersion); err != nil {
		return
	}
	checks := application.updater.checks
	window := application.window
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
		defer cancel()
		updater, err := newReleaseUpdater()
		if err != nil {
			return
		}
		latest, found, err := updater.DetectLatest(ctx, selfupdate.ParseSlug(updateRepository))
		if err != nil || !found || !newerVersion(appVersion, latest.Version()) {
			return
		}
		checks <- latest
		window.Invalidate()
	}()
}

// idleForUpdate reports whether nothing runs that a restart would cut short:
// no acquisition or Live View, no auto run, no cycle sent or running, and the
// heater idle (or no heater firmware).
func (application *App) idleForUpdate() bool {
	if application.session.Active || application.auto != nil {
		return false
	}
	if application.cycleActive || application.pendingCycle != "" {
		return false
	}
	return !application.heaterKnown || application.heaterIdle()
}

// canUpdate reports whether the Update button works now.
func (application *App) canUpdate() bool {
	updater := &application.updater
	return updater.release != nil && !updater.running && application.idleForUpdate()
}

// startUpdate downloads the newer release and puts it in place of this
// binary in the background.
func (application *App) startUpdate() {
	if !application.canUpdate() {
		return
	}
	updater := &application.updater
	updater.running = true
	release := updater.release
	results := updater.results
	window := application.window
	application.message = "Downloading version " + release.Version() + " ..."
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateDownloadTimeout)
		defer cancel()
		results <- installRelease(ctx, release)
		window.Invalidate()
	}()
}

// installRelease downloads the release, checks it and replaces this binary.
func installRelease(ctx context.Context, release *selfupdate.Release) error {
	executable, err := selfupdate.ExecutablePath()
	if err != nil {
		return err
	}
	updater, err := newReleaseUpdater()
	if err != nil {
		return err
	}
	return updater.UpdateTo(ctx, release, executable)
}

// receiveUpdate takes the outcome of the startup check and of a download.
// A finished download restarts the app, unless a run was started meanwhile:
// then the new version starts the next time the app opens.
func (application *App) receiveUpdate() {
	updater := &application.updater
	select {
	case release := <-updater.checks:
		updater.release = release
	case err := <-updater.results:
		updater.running = false
		version := updater.release.Version()
		switch {
		case err != nil:
			application.message = "Update failed: " + err.Error()
		case !application.idleForUpdate():
			updater.release = nil
			application.message = "Version " + version + " is installed; it starts the next time the app opens."
		default:
			application.restart(version)
		}
	default:
	}
}

// restart starts the new binary with the same arguments (the data folder)
// and closes this one. If the new binary does not start, the app stays open
// and asks to be reopened.
func (application *App) restart(version string) {
	application.updater.release = nil
	executable, err := selfupdate.ExecutablePath()
	if err == nil {
		err = exec.Command(executable, os.Args[1:]...).Start()
	}
	if err != nil {
		application.message = "Version " + version + " is installed; close and reopen the app to use it."
		return
	}
	application.shutdown()
	os.Exit(0)
}
