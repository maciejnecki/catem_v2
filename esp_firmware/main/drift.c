// Drift and loss-law fit, see drift.h.
#include "drift.h"

#include <math.h>
#include <stdlib.h>

#include "config.h"
#include "io.h"
#include "timebase.h"

// 2 s readings = 120 s
#define HISTORY_COUNT 61

// Pairs closer than this do not enter the robust slope, s
#define PAIR_MIN_S 20.0f

// A reading this far off the robust trend is reported, K
#define ODD_KELVIN 0.10f

// Loss-law fit: skip, window length and duration, ms; most windows
#define FIT_SKIP_MS   300000
#define FIT_WINDOW_MS 150000
#define FIT_MAX_MS    3600000
#define FIT_MAX_WINDOWS 24

// Ring of heater-off readings
static float history_temperature[HISTORY_COUNT];
static uint32_t history_ms[HISTORY_COUNT];
static uint8_t history_count, history_next;

// Slopes between all pairs, for the median
static float pair_slopes[HISTORY_COUNT * (HISTORY_COUNT - 1) / 2];

// Loss-law fit: running sums of the current window, and per window the
// cooling rate and the mean temperature above the room
static bool fitting;
static uint32_t fit_start_ms, fit_window_ms;
static float window_count, window_sum_t, window_sum_temperature, window_sum_tt, window_sum_t_temperature;
static float window_delta[FIT_MAX_WINDOWS];
static float window_slope[FIT_MAX_WINDOWS];
static uint8_t window_total;

void drift_reset(void) {
    history_count = 0;
    history_next = 0;
}

void drift_push(float temperature) {
    history_temperature[history_next] = temperature;
    history_ms[history_next] = now_ms();
    history_next = (history_next + 1) % HISTORY_COUNT;
    if(history_count < HISTORY_COUNT) history_count++;
}

uint8_t drift_count(void) {
    return history_count;
}

// Ring position of the position-th oldest stored reading.
static uint8_t oldest(uint8_t position) {
    return (history_next + HISTORY_COUNT - history_count + position) % HISTORY_COUNT;
}

float drift_slope_least_squares(void) {
    if(history_count < 2) return 0.0f;
    double sum_t = 0, sum_temperature = 0, sum_tt = 0, sum_t_temperature = 0;
    uint32_t first_ms = history_ms[oldest(0)];
    for(uint8_t position = 0; position < history_count; position++) {
        uint8_t slot = oldest(position);
        double seconds = (history_ms[slot] - first_ms) / 1000.0, temperature = history_temperature[slot];
        sum_t += seconds;
        sum_temperature += temperature;
        sum_tt += seconds * seconds;
        sum_t_temperature += seconds * temperature;
    }
    double denominator = history_count * sum_tt - sum_t * sum_t;
    return denominator > 0 ? (float)((history_count * sum_t_temperature - sum_t * sum_temperature) / denominator)
                           : 0.0f;
}

static int compare_floats(const void* first, const void* second) {
    float a_value = *(const float*)first, b_value = *(const float*)second;
    return (a_value > b_value) - (a_value < b_value);
}

// Up to about a quarter of the readings can be wrong without moving it; a
// real warming or cooling still shows, because then most pairs agree. With
// an even number of pairs the median is the mean of the two middle slopes.
float drift_slope(void) {
    if(history_count < 2) return 0.0f;
    uint16_t pairs = 0;
    for(uint8_t first = 0; first < history_count; first++) {
        uint8_t first_slot = oldest(first);
        for(uint8_t second = first + 1; second < history_count; second++) {
            uint8_t second_slot = oldest(second);
            float seconds = (history_ms[second_slot] - history_ms[first_slot]) / 1000.0f;
            if(seconds < PAIR_MIN_S) continue;
            pair_slopes[pairs++] = (history_temperature[second_slot] - history_temperature[first_slot]) / seconds;
        }
    }
    if(pairs == 0) return drift_slope_least_squares();
    qsort(pair_slopes, pairs, sizeof(pair_slopes[0]), compare_floats);
    float median = pair_slopes[pairs / 2];
    if(pairs % 2 == 0) {
        float lower = pair_slopes[pairs / 2 - 1];
        median = 0.5f * (median + lower);
    }
    return median;
}

void drift_report(uint8_t newest) {
    if(history_count < 2) {
        out_printf("[DRIFT] no heater-off history yet\n");
        return;
    }
    float slope = drift_slope(), slope_least_squares = drift_slope_least_squares();

    // Robust line through the median point: its value at the newest reading
    static float detrended[HISTORY_COUNT];
    uint32_t newest_ms = history_ms[(history_next + HISTORY_COUNT - 1) % HISTORY_COUNT];
    for(uint8_t position = 0; position < history_count; position++) {
        uint8_t slot = oldest(position);
        detrended[position] = history_temperature[slot] - slope * ((int32_t)(history_ms[slot] - newest_ms) / 1000.0f);
    }
    qsort(detrended, history_count, sizeof(detrended[0]), compare_floats);
    float line_now = detrended[history_count / 2];

    out_printf("[DRIFT] robust %+.4f K/min, least squares %+.4f K/min, %u readings over %u s\n", slope * 60.0f,
               slope_least_squares * 60.0f, history_count,
               (unsigned)((newest_ms - history_ms[oldest(0)]) / 1000));

    // Readings off the trend, and the largest of them
    uint8_t odd = 0;
    float worst = 0.0f;
    int worst_age = 0;
    for(uint8_t position = 0; position < history_count; position++) {
        uint8_t slot = oldest(position);
        float age = (newest_ms - history_ms[slot]) / 1000.0f;
        float residual = history_temperature[slot] - (line_now - slope * age);
        if(fabsf(residual) > ODD_KELVIN) {
            odd++;
            if(fabsf(residual) > fabsf(worst)) {
                worst = residual;
                worst_age = (int)age;
            }
        }
    }
    if(odd)
        out_printf("[DRIFT] %u reading(s) off the trend by more than %.2f K, largest %+.3f K, %d s ago\n", odd,
                   ODD_KELVIN, worst, worst_age);
    else
        out_printf("[DRIFT] all readings within %.2f K of the trend\n", ODD_KELVIN);

    if(newest > history_count) newest = history_count;
    out_printf("[DRIFT] newest first:");
    for(uint8_t position = 0; position < newest; position++) {
        uint8_t slot = (history_next + HISTORY_COUNT - 1 - position) % HISTORY_COUNT;
        out_printf(" %.3f@-%us", history_temperature[slot], (unsigned)((newest_ms - history_ms[slot]) / 1000));
    }
    out_printf("\n");
}

// dT/dt = (T_amb - T) / tau, tau = c_total * R_ba(T - T_amb), so
// T_amb = T + tau * dT/dt; six iterations, limited to 30 K from the reading.
float drift_room_estimate(float temperature, float slope) {
    if(config.c_total <= 0.0f || config.r_ba <= 0.0f) return temperature;
    float room = temperature;
    for(uint8_t iteration = 0; iteration < 6; iteration++) {
        float tau = config.c_total * rba_at(fabsf(temperature - room));
        room = temperature + tau * slope;
    }
    if(room > temperature + 30.0f) room = temperature + 30.0f;
    if(room < temperature - 30.0f) room = temperature - 30.0f;
    return room;
}

/* ---------------- loss-law fit --------------------------------------- */

static void fit_window_clear(void) {
    window_count = window_sum_t = window_sum_temperature = window_sum_tt = window_sum_t_temperature = 0;
}

void fit_begin(void) {
    fitting = true;
    fit_start_ms = now_ms();
    fit_window_ms = 0;
    window_total = 0;
    fit_window_clear();
}

bool fit_active(void) {
    return fitting;
}

void fit_cancel(void) {
    fitting = false;
}

// Each 150 s window gives a least-squares cooling rate and its mean
// temperature above the room.
bool fit_add(float temperature, float room) {
    uint32_t elapsed = now_ms() - fit_start_ms;
    if(elapsed >= FIT_SKIP_MS) {
        if(fit_window_ms == 0) fit_window_ms = now_ms();
        float seconds = (now_ms() - fit_window_ms) / 1000.0f;
        window_count += 1;
        window_sum_t += seconds;
        window_sum_temperature += temperature;
        window_sum_tt += seconds * seconds;
        window_sum_t_temperature += seconds * temperature;
        if(now_ms() - fit_window_ms >= FIT_WINDOW_MS && window_total < FIT_MAX_WINDOWS) {
            float denominator = window_count * window_sum_tt - window_sum_t * window_sum_t;
            if(denominator > 0.0f) {
                window_slope[window_total] =
                    (window_count * window_sum_t_temperature - window_sum_t * window_sum_temperature) / denominator;
                window_delta[window_total] = window_sum_temperature / window_count - room;
                window_total++;
            }
            fit_window_ms = now_ms();
            fit_window_clear();
        }
    }
    return elapsed >= FIT_MAX_MS;
}

/* With the heat capacity known the loss at a window's temperature is
 * P = C_total * |dT/dt|. Relative to the hold point (dT0, P0 = dT0 / r_ba):
 *     ln(P / P0) = n * ln(dT / dT0)      ->  n = sum(x*y) / sum(x*x)
 * Needs at least 6 windows reaching below 60 % of dT0; n is limited to
 * 0.8..1.6. */
void fit_finalize(void) {
    fitting = false;
    float hold_power = config.rba_dT0 / config.r_ba;
    float sum_xy = 0, sum_xx = 0, lowest = 1e9f;
    uint8_t used = 0;
    out_printf("[FIT] window  dT[K]   P[W]   R_ba[K/W]\n");
    for(uint8_t window = 0; window < window_total; window++) {
        if(window_slope[window] >= 0.0f || window_delta[window] <= 1.0f) continue;
        float power = -window_slope[window] * config.c_total;
        float x_value = logf(window_delta[window] / config.rba_dT0), y_value = logf(power / hold_power);
        sum_xy += x_value * y_value;
        sum_xx += x_value * x_value;
        used++;
        if(window_delta[window] < lowest) lowest = window_delta[window];
        out_printf("[FIT] %5u  %6.2f  %6.3f  %6.2f\n", window, window_delta[window], power,
                   window_delta[window] / power);
    }
    if(used >= 6 && lowest < 0.6f * config.rba_dT0 && sum_xx > 0.0f) {
        float exponent = sum_xy / sum_xx;
        if(exponent < 0.8f) exponent = 0.8f;
        if(exponent > 1.6f) exponent = 1.6f;
        config.loss_n = exponent;
        config_save();
        out_printf("[FIT] loss_n %.3f  (R_ba %.2f K/W at %.1f K, %.2f K/W at 10 K)\n", exponent, config.r_ba,
                   config.rba_dT0, rba_at(10.0f));
        out_printf("[FIT] model complete for #%u %s ('export' prints it as a code line)\n",
                   (unsigned)PROFILE_DEFS[profile_index].id, PROFILE_DEFS[profile_index].name);
    } else {
        out_printf("[FIT] not enough cool-down data (%u windows, lowest %.1f K) -- loss_n stays %.2f\n", used,
                   used ? lowest : 0.0f, config.loss_n);
    }
}
