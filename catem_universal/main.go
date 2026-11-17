// CATEM universal: desktop app (Mac and Windows) for the Pico 2 recorder
// (apps/catem_pico). The Pico only acquires: in its continuous mode it streams
// every raw conversion. All processing happens here: sample rejection, an
// ordered chain of filters, and timed averages, drawn on a live graph. Every
// conversion is saved to raw_<start>.csv and every timed average to
// timed_<start>.csv in the data folder (default ~/Documents/catem_runs, or
// the first command-line argument).
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gioui.org/app"
	"gioui.org/font/gofont"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// App is the whole application state; it is only touched from the window
// goroutine. The Pico link queues events that each frame drains.
type App struct {
	window    *app.Window
	theme     *material.Theme
	directory string
	settings  AppSettings
	dirty     bool
	widgets   *controls

	pico      *Pico
	connected bool
	port      string
	picoState string
	message   string

	session   Session
	processor Processor
	graph     Graph
	stability Stability

	toolbarHeight   int
	showDiagnostics bool
	diagnostics     Diagnostics
	diagnosticsTime time.Time
}

func main() {
	directory := filepath.Join(homeDirectory(), "Documents", "catem_runs")
	if len(os.Args) > 1 {
		directory = os.Args[1]
	}
	go func() {
		window := new(app.Window)
		window.Option(app.Title("CATEM universal"), app.Size(unit.Dp(1440), unit.Dp(900)),
			app.MinSize(unit.Dp(1000), unit.Dp(640)))
		application := newApp(window, directory)
		application.run()
		os.Exit(0)
	}()
	app.Main()
}

// homeDirectory is the user's home folder, or the working folder if unknown.
func homeDirectory() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return home
}

// newApp loads the settings and starts the Pico link.
func newApp(window *app.Window, directory string) *App {
	theme := material.NewTheme()
	theme.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	theme.Palette.ContrastBg = colourProcessed
	settings := loadSettings(directory)
	application := &App{
		window:    window,
		theme:     theme,
		directory: directory,
		settings:  settings,
		widgets:   newControls(settings),
		graph:     Graph{Follow: true},
		picoState: "unknown",
	}
	application.pico = NewPico(window.Invalidate)
	return application
}

// run is the window event loop.
func (application *App) run() {
	var ops op.Ops
	for {
		switch received := application.window.Event().(type) {
		case app.DestroyEvent:
			application.shutdown()
			return
		case app.FrameEvent:
			gtx := app.NewContext(&ops, received)
			application.update()
			application.layoutWindow(gtx)
			if application.dirty {
				application.dirty = false
				saveSettings(application.directory, application.settings)
				application.update()
				application.window.Invalidate()
			}
			received.Frame(gtx.Ops)
		}
	}
}

// update applies the Pico events and brings processing and the timed
// average up to date.
func (application *App) update() {
	for _, event := range application.pico.Drain() {
		application.handlePicoEvent(event)
	}
	application.processor.Update(application.session.Raw, application.settings.Processing)
	application.stability = Stability{}
	if application.session.Active {
		application.session.UpdateTimed(&application.processor, application.settings.Processing)
		result := application.processor.result
		application.stability = assessStability(result.kept, result.processed,
			secondsToSamples(application.settings.TimedSeconds), application.settings.StabilityK)
	}
}

// handlePicoEvent reacts to one event from the link. On (re)connection the
// Pico's state decides: an acquisition in progress resumes streaming; a
// stream nobody asked for is stopped; a recorded run from the terminal apps
// is left alone.
func (application *App) handlePicoEvent(event PicoEvent) {
	session := &application.session
	switch event.Kind {
	case "connected":
		application.connected, application.port = true, event.Port
		application.message = ""
	case "disconnected":
		application.connected = false
		application.picoState = "disconnected"
		if session.Active {
			application.message = "Pico disconnected (" + event.Text + "); reconnecting, acquisition continues."
		}
	case "state":
		application.picoState = event.State
		switch {
		case session.Active && event.State == "idle":
			application.pico.Send("cont")
		case !session.Active && event.State == "cont":
			application.pico.Send("stop")
			application.picoState = "idle"
		case event.State == "run" || event.State == "done":
			application.message = fmt.Sprintf("The Pico holds a recorded run (%s). Finish or clear it with "+
				"catem_mac / catem_win before acquiring here.", event.State)
		}
	case "temp":
		if session.Active {
			session.SetTemp(event.Temp)
		}
	case "sample":
		if session.Active {
			application.picoState = "cont"
			session.AddSample(event.Sample, event.Code)
		}
	case "status":
		if session.Active {
			session.Gaps, session.Timeouts, session.Dropped = event.Gaps, event.Timeouts, event.Dropped
		}
	case "error":
		if strings.HasPrefix(event.Text, "@err,busy") && session.Active {
			session.Stop()
		}
		application.message = "Pico: " + event.Text
	}
}

// toggleSession starts or stops an acquisition.
func (application *App) toggleSession() {
	session := &application.session
	if session.Active {
		application.pico.Send("stop")
		session.Stop()
		application.picoState = "idle"
		return
	}
	if !application.connected {
		application.message = "Connect the Pico first."
		return
	}
	if err := session.Start(application.directory); err != nil {
		application.message = err.Error()
		return
	}
	application.message = ""
	application.processor = Processor{}
	application.graph.Follow = true
	application.pico.Send("cont")
}

// newRecordingFile clears the table and the graph and starts new recording
// files, while the Pico keeps streaming.
func (application *App) newRecordingFile() {
	if !application.session.Active {
		return
	}
	if err := application.session.Restart(); err != nil {
		application.message = err.Error()
		return
	}
	application.message = ""
	application.processor = Processor{}
	application.graph.Follow = true
	application.graph.refitNeeded = true
	widgets := application.widgets
	widgets.resultsShown, widgets.resultRows = 0, nil
	widgets.resultsList.Position = layout.Position{}
}

// startTimed begins a timed average when acquiring and none is running.
func (application *App) startTimed() {
	session := &application.session
	if session.Active && session.Pending == nil {
		session.StartTimed(application.settings.TimedSeconds)
	}
}

// shutdown stops the Pico's stream and closes the files when the window closes.
func (application *App) shutdown() {
	if application.session.Active {
		application.pico.Send("stop")
		time.Sleep(300 * time.Millisecond)
		application.session.Stop()
	}
	saveSettings(application.directory, application.settings)
}
