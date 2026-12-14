// Energy-budget controller for an aluminium heater block: PT1000 via the
// MAX31865, cartridge heaters switched through the UCC27511 gate driver on
// IO10. See heater.c for the principle, the measured history and the
// safety notes.

#pragma once

#include <stdbool.h>
#include <stdint.h>

typedef enum {
    HeaterIdle,
    HeaterPulse,
    HeaterSettle,
    HeaterHold,
    HeaterFault,
    HeaterWatch,
    HeaterPrestart,
} HeaterState;

// Drives the heater gate low. The very first thing at boot.
void heater_gate_begin(void);

// Starts the MAX31865 and sets its mains filter from the configuration
// (after config_load).
void heater_begin(void);

// One pass of the controller: the room sensor, the state-independent
// guards, then the current state's service. Called continuously by the
// heater task.
void heater_service(void);

HeaterState heater_state(void);
const char* heater_state_name(void);

// Last valid block reading, degC (NAN before the first).
float heater_temperature(void);
bool heater_sensor_ok(void);

// True during PULSE, SETTLE, HOLD and PRESTART.
bool heater_run_active(void);

// True if the running run uses the fast heat-up.
bool heater_run_fast(void);

// Seconds in HOLD (0 outside HOLD).
uint32_t heater_hold_elapsed_s(void);

// The fault's reason ("" outside FAULT).
const char* heater_fault_message(void);

// Gate off and IDLE: a cycle's hold completed without a loss-law fit.
void heater_go_idle(void);

/* ---------------- commands ------------------------------------------- */

void heater_stop(void);
void heater_start(void);

// 'status': a fresh block reading first whenever no run is active.
void heater_status(void);

// 'reset': discards the learned model ('save' to persist).
void heater_reset_model(void);

void heater_clear_fault(void);

// 'cal <T>': shifts cal_offset so the current reading becomes actual.
void heater_calibrate(float actual);

// 'monitor': a block reading, the room and the pressure sensor.
void heater_monitor(void);

// 'profile <id>' or 'profile default', only while no run is active.
void heater_select_profile(const char* argument);

// 'log csv' / 'log text'.
void heater_log_csv(bool csv);
