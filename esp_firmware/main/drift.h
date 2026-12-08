// Room temperature from the block's own drift, and the heat-loss law.
//
// DRIFT: while the heater is off (IDLE, WATCH, PRESTART) the block is read
// every DRIFT_SAMPLE_MS and the last 120 s are kept. The robust drift is the
// Theil-Sen slope: the median of the slopes between all pairs of readings at
// least 20 s apart, so one bad reading cannot block a start. With a learned
// model the drift gives the room temperature from the cooling time constant
//     T_amb = T + tau(T - T_amb) * dT/dt
//
// LOSS-LAW FIT: after a learning run, WATCH fits how heat loss grows with
// (T - T_amb). The first 5 min are skipped (heat still spreading inside the
// block), then the cooling rate is measured over 150 s windows for up to
// 60 min.

#pragma once

#include <stdbool.h>
#include <stdint.h>

// Heater-off reading period, and the readings needed before a 'start'
// (60 s)
#define DRIFT_SAMPLE_MS 2000
#define DRIFT_MIN_COUNT 31

// Forgets the stored readings.
void drift_reset(void);

// Stores one heater-off reading taken now.
void drift_push(float temperature);

// Number of stored readings.
uint8_t drift_count(void);

// Robust (Theil-Sen) drift, K/s; least squares when no pair is far enough
// apart.
float drift_slope(void);

// Ordinary least-squares drift, K/s. For the diagnostic print only: one bad
// reading at the end of the window moves it by ~0.05 K/min per kelvin of
// error.
float drift_slope_least_squares(void);

// Prints both slopes, readings far off the robust trend and the newest
// readings. Used by 'drift' and when a learning start is refused.
void drift_report(uint8_t newest);

// Room temperature from the reading and its drift (solved iteratively, tau
// depends on T_amb); without a learned model the reading itself.
float drift_room_estimate(float temperature, float slope);

// Starts the loss-law fit (after a learning run's hold).
void fit_begin(void);

// True while the loss-law fit runs.
bool fit_active(void);

// Ends the loss-law fit without a result (a new run starts).
void fit_cancel(void);

// Adds a WATCH reading with this run's room temperature; true once the fit
// has run for its full 60 min.
bool fit_add(float temperature, float room);

// Ends the fit: computes loss_n from the windows, stores it and saves.
void fit_finalize(void);
