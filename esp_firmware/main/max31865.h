// MAX31865 RTD converter (the heater block's PT1000, 2-wire) on the shared
// SPI bus (spi_bus.h). One conversion at a time, with the bias switched on
// only for it: the sequence of Adafruit_MAX31865 (library 1.6), which the
// heater controller was validated with. Every register access locks the bus
// for that access only, so the ADS1220 can be read during the waits.

#pragma once

#include <stdbool.h>
#include <stdint.h>

// 2-wire mode, bias and automatic conversion off, fault thresholds wide
// open, faults cleared.
void max31865_begin(void);

// One conversion: bias on, 10 ms, one-shot, 65 ms, read. Returns the 15-bit
// ratio to the reference (the fault bit removed). Blocks about 75 ms.
uint16_t max31865_read_rtd(void);

// Runs the automatic fault detection and returns the fault status (0 = none).
uint8_t max31865_read_fault(void);

// Clears the fault status.
void max31865_clear_fault(void);

// The 50 Hz (true) or 60 Hz (false) mains notch.
void max31865_enable_50hz(bool on);
