// All text in and out of the board, for the heater task and the optical task
// alike.
//
// Output: every line goes to the native USB port and to Bluetooth LE, both
// at once. Producers only put whole lines into one ring buffer (so lines
// from the two tasks never mix and keep their order) and never wait; a
// writer task hands each line to every sink that has room for all of it.
// Stream lines (@v @f @s @rtd while streaming) are sent now or dropped;
// other lines wait up to TEXT_WAIT_MS per sink. A slow sink drops its own
// lines and never holds up the other.
//
// Input: an input task assembles lines from both sources (LF or CR ends a
// line, a line over 95 characters is answered with @err,long) and routes
// them: the optical commands to the optical task, everything else to the
// heater's queue, read by the heater task with io_take_heater_line().

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

// Command lines: at most 95 characters
#define IO_LINE_BYTES 96

// Starts the USB port, the output ring buffer and the writer task.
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

// Takes the next command line for the heater into line (IO_LINE_BYTES);
// false if there is none.
bool io_take_heater_line(char* line);

// The heater's text output: formats like printf and collects the text into
// lines, queueing each whole line (or 255 characters without a newline).
// Used by the heater task only.
void out_printf(const char* format, ...) __attribute__((format(printf, 1, 2)));
