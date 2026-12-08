// I2C bus of the control board (SDA IO18, SCL IO1, 100 kHz, board pull-ups
// R27/R28 plus the ESP's weak internal ones): the TMP117 room sensor and
// the XGZP6847D pressure sensor. Every transaction gives up after 20 ms, so
// a stuck bus cannot hang the heater task. Used by the heater task only.

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

// Starts the bus (again after i2c_bus_end).
void i2c_bus_begin(void);

// Releases the bus and its pins.
void i2c_bus_end(void);

// True if a device acknowledges its address.
bool i2c_bus_probe(uint8_t address);

// Writes length bytes to a device; false on any bus error or missing ACK.
bool i2c_bus_write(uint8_t address, const uint8_t* bytes, size_t length);

// Writes the register pointer, then reads length bytes after a repeated
// start; false on any bus error or missing ACK.
bool i2c_bus_read_register(uint8_t address, uint8_t reg, uint8_t* bytes, size_t length);
