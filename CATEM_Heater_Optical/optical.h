// Optical acquisition: the ADS1220 light detector and the S9705 counter,
// streamed at 20 SPS by its own FreeRTOS task with the line protocol of
// esp_firmware/main/main.c. See optical.cpp for the protocol.

#pragma once

#include <stdbool.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define OPTICAL_VERSION "3.0.0+heater"

// Sets up the S9705 counter, powers the ADC down and starts the task.
// The SPI bus must be started first.
void optical_begin(void);

// Called by the input task with a trimmed command line. Takes state, cont,
// ostop and check (queued for the optical task) and returns true; any other
// line is left to the heater.
bool optical_command(const char* line);

// True while streaming (also while a cont is queued).
bool optical_streaming(void);

// The cycle, driven by the loop task: while a cycle runs, ostop is refused.
// optical_cycle_start() starts the stream; optical_cycle_end() stops it and
// then sends @cycle,end,<reason>, after the last sample.
void optical_cycle_start(void);
void optical_cycle_end(const char* reason);

// The heater's latest RTD reading, for @rtd and @check. valid false: the
// conversion failed, fault is the MAX31865 fault status or FF.
void rtd_publish(float temp_c, uint8_t fault, bool valid);

#ifdef __cplusplus
}
#endif
