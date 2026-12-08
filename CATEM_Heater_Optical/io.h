// All text in and out of the board, for the heater (loop task) and the
// optical stream (optical task) alike.
//
// Output: every line goes to USB (HWCDC), to UART0 when "USB CDC On Boot" is
// off, and to Bluetooth LE, all at once. Producers only put whole lines into
// one ring buffer (so lines from the two tasks never mix and keep their
// order) and never wait; a writer task hands each line to every sink that
// has room for all of it. Stream lines (@v @f @s @rtd while streaming) are
// sent now or dropped, as in esp_firmware; other lines wait up to
// TEXT_WAIT_MS per sink. A slow sink drops its own lines and never holds up
// the others.
//
// Input: an input task assembles lines from all three sources (LF or CR ends
// a line, a line over 95 characters is answered with @err,long) and routes
// them: the optical commands to the optical task, everything else to the
// heater's queue, read by handleSerial() in the loop task.

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// Starts the USB (and UART) ports, the output ring buffer and the writer task.
void io_begin(void);

// Starts the input task; after ble_link_init() and optical_begin().
void io_start_input(void);

// Queues text (one or more whole lines, ending in '\n') for all sinks. Never
// waits. A stream line is refused when the ring is nearly full, so the
// heater's text always finds room. Returns false if the text was dropped.
bool io_send(const char* text, size_t length, bool stream);

// Stream lines not delivered to the active link (the one the last command
// came from), or not queued at all: the "dropped" of @s.
uint32_t io_dropped(void);
void io_dropped_reset(void);

// Heater text lines lost because the ring buffer was full.
uint32_t io_heater_dropped(void);

#ifdef __cplusplus
}

#include <Print.h>
#include <WString.h>

// Takes the next command line for the heater; false if there is none.
bool io_takeHeaterLine(String& line);

// The heater's Serial: collects printed text and queues each whole line.
// Used by the loop task only.
class OutPrint : public Print {
public:
    size_t write(uint8_t character) override;
    size_t write(const uint8_t* buffer, size_t size) override;

private:
    char line[256];
    size_t length = 0;
    void flushLine(void);
};

extern OutPrint Out;
#endif
