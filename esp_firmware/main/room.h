// Room temperature: TMP117 on the control board's J11 (I2C 0x48, ADD0 to
// GND, board pull-ups 4.7 kohm).
//
// The chip converts continuously (8 averages, one result per second); the
// firmware reads the result register every 5 s (well under 1 ms of bus
// time), never while a HOLD cycle has the heater on, so hold on-times stay
// exact. Device ID 0x117 is checked at boot. ALERT is not used. Readings are
// smoothed with a 20 s filter. Only a lost sensor is announced; the room
// value itself is in 'status' and in every log line.
//
// With a valid reading every run uses the MEASURED room temperature, and it
// follows the sensor during the run. Without a sensor, or after 30 s without
// a valid reading, the heater falls back to the drift estimate (drift.h).

#pragma once

#include <stdbool.h>
#include <stdint.h>

#define ROOM_NAME  "TMP117"
#define ROOM_WHERE "TMP117 on I2C 0x48, SDA IO18, SCL IO1"

// Starts the I2C bus, checks the ID, sets the configuration and waits for
// the first result (blocking up to ~1.1 s; call with the heater off).
void room_begin(void);

// Called every heater loop pass. Announces a lost or recovered sensor
// (run_keeps_value: the message says the run keeps its last value), then
// takes one reading every 5 s unless skip_read. True when a new valid
// reading was accepted.
bool room_service(bool skip_read, bool run_keeps_value);

// True with a valid reading from the last 30 s.
bool room_valid(void);

// Filtered room temperature, degC (NAN = never read).
float room_temperature(void);

// Last unfiltered reading, degC.
float room_raw(void);

// Age of the last valid reading, ms.
uint32_t room_age_ms(void);

// Last read problem ("" = none).
const char* room_error(void);
