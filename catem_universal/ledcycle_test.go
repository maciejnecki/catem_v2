package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The cycle starts with blue, swaps when each on-time is up and keeps its
// schedule when a swap comes late; stopping it switches both LEDs off.
func TestLEDCycleSwaps(test *testing.T) {
	application, link := cycleBench(test, "3.2.1")
	application.settings.LEDBlueSeconds, application.settings.LEDRedSeconds = 2, 0.5

	application.toggleLEDCycle()
	start := application.ledCycle.nextSwap.Add(-2 * time.Second)
	application.stepLEDCycle(start.Add(1900 * time.Millisecond))
	application.stepLEDCycle(start.Add(2100 * time.Millisecond))
	application.stepLEDCycle(start.Add(2400 * time.Millisecond))
	application.stepLEDCycle(start.Add(2500 * time.Millisecond))
	application.toggleLEDCycle()

	want := []string{"blue on", "red on", "blue on", "blue off", "red off"}
	if !slices.Equal(link.sent, want) {
		test.Errorf("sent %q\nwant %q", link.sent, want)
	}
	if application.ledCycle.active {
		test.Error("the cycle still runs after stopping")
	}
}

// Red or Blue pressed during the cycle stops it and switches nothing else;
// the pump does not touch the cycle.
func TestLEDCycleManualButtons(test *testing.T) {
	application, link := cycleBench(test, "3.2.1")
	pump, red := outputIndex(test, "pump"), outputIndex(test, "red")

	application.toggleLEDCycle()
	application.toggleOutput(pump)
	application.toggleOutput(red)
	application.toggleOutput(red)

	want := []string{"blue on", "pump", "blue off", "red off", "red"}
	if !slices.Equal(link.sent, want) {
		test.Errorf("sent %q\nwant %q", link.sent, want)
	}
}

// A disconnection ends the cycle without sending anything.
func TestLEDCycleDisconnect(test *testing.T) {
	application, link := cycleBench(test, "3.2.1")
	application.toggleLEDCycle()
	receive(test, application, "@out,0,0,0,100")
	application.handlePicoEvent(PicoEvent{Kind: "disconnected"})
	application.stepLEDCycle(time.Now().Add(time.Hour))

	if application.ledCycle.active || len(link.sent) != 1 {
		test.Errorf("active %t, sent %q", application.ledCycle.active, link.sent)
	}
	if application.ledState() != "" {
		test.Errorf("LED state %q after disconnecting, want empty", application.ledState())
	}
}

// Each raw row's led cell is the LED the board last reported: empty before
// any @out, then off, blue or red.
func TestLEDColumn(test *testing.T) {
	application, _ := cycleBench(test, "3.2.1")
	if !application.startSession("led", false) {
		test.Fatal(application.message)
	}
	receive(test, application, "@v,0,1000,-")
	receive(test, application, "@out,0,0,0,0")
	receive(test, application, "@v,1,1000,-")
	receive(test, application, "@out,0,0,0,100")
	receive(test, application, "@v,2,1000,-")
	receive(test, application, "@out,0,0,40,0")
	receive(test, application, "@v,3,1000,-")
	application.stopSession()

	content, err := os.ReadFile(rawFiles(test, application)[0])
	if err != nil {
		test.Fatal(err)
	}
	for _, want := range []string{",flag,led\n", "\n0,0.00,1000,35.7389,-,,,,,\n", "\n1,0.05,1000,35.7389,-,,,,,off\n",
		"\n2,0.10,1000,35.7389,-,,,,,blue\n", "\n3,0.15,1000,35.7389,-,,,,,red\n"} {
		if !strings.Contains(string(content), want) {
			test.Fatalf("raw file lacks %q:\n%s", want, content)
		}
	}
}

// Samples with red or blue reported on, by the cycle or by hand, form spans
// that end at off; an opened raw file gives the same spans from its led
// column.
func TestLEDSpans(test *testing.T) {
	application, _ := cycleBench(test, "3.2.1")
	if !application.startSession("spans", false) {
		test.Fatal(application.message)
	}
	for sample, out := range []string{"0,0,0,0", "0,0,0,100", "0,0,0,100", "0,0,100,0", "0,0,100,0", "0,0,100,0",
		"0,0,0,0", "0,0,0,100"} {
		receive(test, application, "@out,"+out)
		receive(test, application, fmt.Sprintf("@v,%d,1000,-", sample))
	}
	application.stopSession()

	want := []LEDSpan{{Colour: "blue", Start: 1, End: 3}, {Colour: "red", Start: 3, End: 6},
		{Colour: "blue", Start: 7, End: 8}}
	if !slices.Equal(application.session.LEDSpans, want) {
		test.Errorf("spans %+v\nwant %+v", application.session.LEDSpans, want)
	}
	file, err := os.Open(rawFiles(test, application)[0])
	if err != nil {
		test.Fatal(err)
	}
	defer file.Close()
	opened, err := readRawTrace(file, filepath.Base(file.Name()))
	if err != nil {
		test.Fatal(err)
	}
	if !slices.Equal(opened.LEDSpans, want) {
		test.Errorf("opened spans %+v\nwant %+v", opened.LEDSpans, want)
	}
}
