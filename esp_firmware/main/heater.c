/* ===========================================================================
 * Heater controller, see heater.h.
 *
 * Energy-budget controller for an aluminium block (block #2: 96.75 g,
 * cartridge pair #2: 6.28 ohm at the terminal, 24 V), PT1000 via MAX31865
 * on the shared SPI bus, cartridge heaters switched by the UCC27511 gate
 * driver and 2x IPD50N06S4L-12 on the control board.
 *
 * PRINCIPLE
 *   The heater is the only energy source. Inject at most the energy needed
 *   to reach the target and the block cannot equilibrate above it:
 *
 *       T_final <= T_start + E_delivered / C
 *
 *   In heater on-time, which is the actual control variable:
 *
 *       t_on = k * (T_target - T),      k = C / P_heater
 *
 *   k starts at a guaranteed lower bound and is then measured from the
 *   block's own response. Undershoot is always safe.
 *
 * ---------------------------------------------------------------------------
 * MEASURED ON BLOCK #1 (68 g) -- history, NOT valid for block #2
 *   (6 V supply, real power 19.5 W, bare block suspended in air, setpoint
 *   40 degC)
 *   k (pulse 1)     4.728 s/K
 *   C_eff           92 J/K  (bare block alone is 61; sheath, screws, vial
 *                   and mounting add ~31)
 *   P_loss          1.48 W at 18.67 K above ambient  -> R_ba 12.6 K/W
 *   At 65 degC, 30 min hold: duty_del 16.245 %, P_loss 3.168 W,
 *   R_ba 13.68 K/W, C_eff 93.4 J/K. Hold held -0.032 to +0.138 K.
 *   Nine runs to date, up to a 95 degC setpoint. The pulse phase has never
 *   exceeded setpoint. The hold phase has read one ADC count (0.034 K)
 *   above it as residual heat redistributed -- no energy was added, the
 *   interlock was already active.
 *   NOTE: C_eff is only valid from a COLD start. A run begun on a warm
 *   block inflates even the first pulse's k.
 *   NOTE: P_loss and R_ba are only valid from a long, settled, unsaturated
 *   hold. The summary checks this and says so when it is not met.
 *
 * 24 V CARTRIDGE CHANGE (2026-10)
 *   Hold PI gains are expressed in WATTS and divided by p_real, so the hold
 *   behaves identically at any heater power. The values reproduce the
 *   tuning validated at 6 V / 19.5 W. Duty-based gains would have made the
 *   hold 4x more aggressive at ~78 W.
 *
 * FAST HEAT-UP (2026-10)
 *   Two modes, chosen automatically at 'start':
 *   LEARNING  (nothing learned, or after 'reset'): pulses with settles. It
 *             also records the post-cut rise (how far the reading keeps
 *             climbing after the heater stops) and, at the end of a valid
 *             hold, R_ba. Both are saved automatically together with k.
 *   FAST      (model learned): ONE continuous full-power pulse, cut when
 *             the reading reaches  setpoint - post_rise - fast_reserve,
 *             then a coast until the reading stops rising, then HOLD.
 *             No settles, no learning: the plant is assumed unchanged.
 *             Hold feedforward comes from the learned loss model and the
 *             room temperature.
 *   The energy budget k*gap*(1-margin) still caps the fast pulse, so the
 *   equilibrium temperature stays below setpoint whatever the sensor says.
 *
 * ROBUSTNESS (2026-10)
 *   Room temperature: never assumed equal to the start reading. While idle
 *   the block is read every 2 s; at 'start' the drift of the last 60-120 s
 *   gives the room temperature from the learned cooling time constant
 *   (drift.h), or the room sensor gives it directly (room.h).
 *   A learning run refuses to start until the block has stopped drifting,
 *   and needs hold_s >= 1200 (a shorter hold is not yet steady).
 *   After power-up, 'start' first collects 60 s of drift (PRESTART).
 *   Learned in the learning run, in addition to k, R_ba and post_rise:
 *     c_total  total heat capacity, from the energy balance of the run
 *     loss_n   how heat loss grows with (T - T_amb), from a 60 min WATCH fit
 *   Fast runs use both: feedforward and energy debt follow the room
 *   temperature and the measured loss law. The energy debt stays open
 *   until it is repaid; its power is limited so that heat still in transit
 *   cannot carry the reading more than DEBT_OVER_K above setpoint.
 *   Hold integral (fast runs): limit 1.56 W + feedforward power, so a room
 *   losing up to twice the modelled heat is still held; while the debt is
 *   open it only integrates within I_BAND_K of setpoint (no wind-up during
 *   the approach), afterwards at any error. Learning runs are unchanged.
 *   A fast run whose hold implies a room temperature >3 K from the start
 *   estimate prints a warning: the setup was probably moved -> relearn.
 *   A fast run whose post-cut rise exceeds the stored one raises it.
 *   Simulated only (three plant models, rooms 10/21/40 degC, cold and warm
 *   starts): highest reading 64.998 degC, no reading outside +-0.2 K after
 *   the first entry, first entry 58-104 s.
 *
 * RTD GLITCH FILTER (2026-11)
 *   A block reading that jumps by more than 0.5 K + rate x (time since the
 *   last reading) is converted again at once; rate = 1.5 K/s while the FAST
 *   or learning pulse heats, 0.3 K/s otherwise. Back near the old value: the
 *   first reading was a glitch and is dropped ('[RTD] glitch rejected').
 *   Close to the first: the step is real and kept. Neither: a third reading
 *   is taken and the median of the three is used. 'status' shows how many
 *   glitches were rejected since boot.
 *
 * START DRIFT CHECK (2026-11)
 *   A learning run starts only if the heater-off drift of the last 120 s is
 *   below 0.03 K/min (robust slope, drift.h). 'drift' prints both slopes,
 *   readings that sit more than 0.10 K off the trend, and the newest 30
 *   readings; a refused start prints the same with the newest 12.
 *
 * MANUAL HEATER: none. The heater runs only under the controller (start /
 *   cycle).
 *
 * LOGGING
 *   Every reading the controller takes during a run is logged: PULSE every
 *   2 s, the reading at heater cut-off, SETTLE/COAST and HOLD every 1 s,
 *   WATCH every 2 s. In 'log csv' mode all of them use the same columns,
 *       t_s,T_degC,setpoint,duty_cmd,duty_del,state,T_room
 *   (T_room is nan without a room sensor) and the header is repeated at
 *   every 'start'. Event lines ([FAST], [HOLD] ...) are interleaved and
 *   always begin with '['; data lines always begin with a digit.
 *   duty_cmd is what the PI asked for; duty_del is the heater time actually
 *   delivered in the cycle just ended. They differ whenever the interlock
 *   refuses a commanded cycle, so only duty_del may be used to compute the
 *   heat loss:   P_loss = duty_del * P_heater.
 *   'reset' discards the whole learned model (k, R_ba, post_rise, c_total,
 *   loss law) together.
 *
 * UNVERIFIED
 *   1. ABORT_TEMP_C is a latch, not a target. Set it from the assay
 *      denaturation point and the vial plastic, whichever is lower.
 *   2. Vial assumed seated in the block from the start of the run.
 *   3. Block-to-liquid offset not yet measured.
 *   4. cal_offset is the ice-point value found with the old breakout; it
 *      must be re-checked on the board.
 *
 * PROCEDURAL RULE THE FIRMWARE CANNOT ENFORCE
 *   The k fingerprint sees only mass_g and p_real. After ANY mechanical
 *   change (insulation, mounting, vial, thermal paste) run 'reset' then
 *   'save' before starting. A stale k inverts the safe direction.
 *
 * HARDWARE PROTECTION THIS FILE CANNOT PROVIDE
 *   A shorted MOSFET ignores every interlock below. Thermal cutoff
 *   (~85-95 degC) bonded to the block, IN SERIES WITH THE HEATER CURRENT,
 *   plus a fuse in the supply line.
 * ======================================================================== */
#include "heater.h"

#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "board.h"
#include "config.h"
#include "driver/gpio.h"
#include "drift.h"
#include "io.h"
#include "max31865.h"
#include "optical.h"
#include "outputs.h"
#include "pressure.h"
#include "room.h"
#include "timebase.h"

/* ---------------- Callendar-Van Dusen (IEC 60751) --------------------- */
#define CVD_A 3.9083e-3f
#define CVD_B (-5.775e-7f)

/* ---------------- hard safety limits (not user-settable) --------------
 * ABORT_TEMP_C: degC, latch.
 * Block #2 (96.75 g) needs ~60-65 s of full power from room temperature to
 * 70 degC [estimate]. 60 s would truncate the fast pulse. The energy budget,
 * not MAX_PULSE_MS, is what prevents overshoot; it only bounds a fault.
 * MAX_GATE_HIGH_MS: continuous-on guard. MAX_PULSES: non-convergence guard.
 * INTERLOCK_MARGIN: K below setpoint at which the gate is inhibited.
 * -------------------------------------------------------------------- */
#define ABORT_TEMP_C     72.0f
#define MAX_PULSE_MS     90000
#define MAX_GATE_HIGH_MS 95000
#define MAX_PULSES       16
#define INTERLOCK_MARGIN 0.05f

// No fresh block reading for this long while energised is a fault
#define FRESH_READING_MS 5000

/* ---------------- timing ----------------------------------------------
 * SLOPE_WINDOW_MS matters more than it looks. One ADC count is 0.034 K, so
 * a slope over 1 s resolves no better than 0.034 K/s -- coarser than the
 * cooling rate being measured. Over 10 s the resolution is 0.0034 K/s.
 * READ_DELAY_MS: electrical blanking before a read. PULSE_CHECK_MS: safety
 * read interval during a pulse. SETTLE_RISE_STOP: K/s, below this the rise
 * is over. HOLD_MIN_OFF_MS guarantees a clean read window. WATCH_PERIOD_MS:
 * post-run temperature print interval.
 * -------------------------------------------------------------------- */
#define READ_DELAY_MS    30
#define PULSE_CHECK_MS   2000
#define SETTLE_MIN_MS    20000
#define SETTLE_MAX_MS    120000
#define SLOPE_WINDOW_MS  10000
#define SETTLE_RISE_STOP 0.005f
#define SETTLE_PERIOD_MS 1000
#define HOLD_PERIOD_MS   1000
#define HOLD_MIN_OFF_MS  250
#define WATCH_PERIOD_MS  2000

/* LEARN_MIN_DT was 5.0 K. In the first real run the opening pulse hit the
 * growth cap, every later pulse then fell below 5 K, and k could never be
 * corrected -- it stayed 19 % under the truth for the entire run. At 2.0 K
 * the quantisation error is still below 2 % of the measurement. K, below
 * this a pulse teaches nothing. */
#define LEARN_MIN_DT 2.0f

// The smallest k a pulse may teach, s/K, and the shortest pulse, ms
#define K_MIN_LEARNED 0.05f
#define PULSE_MIN_MS  50

/* PULSE hands over to HOLD before the loop can stall. Each cycle gains
 * gap*(1-margin) and loses |dT/dt|*t_settle, so the loop has a fixed point at
 *      gap_stall = |dT/dt| * t_settle / (1 - margin)
 * and cannot get below it. A fixed 1.0 K threshold worked at 65 degC by
 * 45 mK and failed outright at 95 degC, where the cooling rate is higher.
 * The threshold therefore scales with the measured cooling rate: two
 * settles' worth of cooling, floored and capped (K). HOLD has no settle
 * phase, so it closes whatever remains, under an interlock that still
 * forbids energising at or above setpoint. */
#define HANDOVER_GAP_MIN 1.0f
#define HANDOVER_GAP_MAX 5.0f

/* ---------------- fast heat-up ----------------------------------------
 * FAST_MIN_GAP: K; below this gap the single pulse would be too short to
 *   reach the steady heating ramp the post-cut rise was learned on, so a
 *   warm block falls back to the learned pulse/settle path.
 * FAST_RESERVE_MIN: K, lower limit on the user-settable reserve (commands).
 * COAST_FLAT_N: consecutive 1 s readings not above the running maximum that
 *   count as "the rise is over".
 * POST_RISE_MIN_ON_MS: only pulses at least this long teach the post-cut
 *   rise; shorter ones never reach the steady ramp.
 * -------------------------------------------------------------------- */
#define FAST_MIN_GAP        10.0f
#define COAST_FLAT_N        3
#define COAST_MAX_MS        60000
#define POST_RISE_MIN_ON_MS 5000

// A fast run's post-cut rise above the stored one by more than this, K,
// raises the stored one
#define POST_RISE_RATCHET 0.05f

/* Energy debt (fast runs only). One long pulse leaves the slow parts (vial,
 * screws, mounting) further behind than three settled pulses do, and the
 * hold PI alone repays that slowly. HOLD therefore adds
 *     P_debt = debt / DEBT_TAU_S,  limited by the heat still in transit
 *     debt   = k*P_real*(T_set - T_start) + E_loss - E_delivered      [J]
 * k*P_real is the learned heat capacity, E_loss the estimated loss to the
 * room since 'start'. The limit and the interlock keep the reading from
 * being pushed past setpoint while the debt is repaid.
 * DEBT_OVER_K 0 and RISE_FACTOR 1.25 chosen in simulation on three plant
 * models fitted to / bracketing block #2, rooms 10-40 degC, cold and warm
 * starts: highest reading 64.998 degC, never outside +-0.2 K after the first
 * entry. RISE_FACTOR 1.0 read 65.100; DEBT_OVER_K +0.05 read 65.134.
 * DEBT_TAU_S s; DEBT_DUTY_MAX duty; DEBT_OVER_K K, in-transit allowance above
 * setpoint; RISE_FACTOR safety factor on post_rise; DEBT_MAX_MS: the debt
 * term ends 10 min into HOLD. */
#define DEBT_TAU_S    20.0f
#define DEBT_DUTY_MAX 0.40f
#define DEBT_OVER_K   0.0f
#define RISE_FACTOR   1.25f
#define DEBT_MAX_MS   600000

// A learning run needs less drift than this, K/s, and a hold this long, s
#define DRIFT_LEARN_LIMIT 0.0005f
#define LEARN_HOLD_MIN_S  1200

// K, the hold integral only acts this close while the debt is open
#define I_BAND_K 0.5f

// K, learning run: block vs room warning
#define ROOM_WARN_K 1.5f

// K, a fast hold implying a room this far from the start value is reported
#define ROOM_HOLD_WARN_K 3.0f

/* ---------------- hold trim -------------------------------------------
 * Gains in WATTS, converted to duty by dividing by p_real. A duty-based gain
 * scales with heater power: the same 0.10 duty/K is 1.95 W/K at 19.5 W but
 * 7.8 W/K at 78 W. The feedforward error the integral must cancel is
 * C_eff * (slope error), a heat flow independent of heater power, so the
 * integral authority belongs in watts too.
 * Values = old duty gains x 19.5 W (the validated 6 V tuning): W per K of
 * error, W per (K*s), and the symmetric clamp in W.
 * -------------------------------------------------------------------- */
#define HOLD_KP_W      1.95f
#define HOLD_KI_W      0.078f
#define HOLD_I_LIMIT_W 1.56f

/* Glitch filter. The block cannot change faster than about 1 K/s (full
 * heater power). RTD_JUMP_K: K allowed on top of the rate; RTD_RATE_HEAT:
 * K/s during PULSE, above the fastest real heating (~1 K/s); RTD_RATE_QUIET:
 * K/s in all other states; RTD_AGREE_K: two readings this close agree;
 * RTD_RECENT_MS: only a reading this recent is compared against. */
#define RTD_JUMP_K     0.5f
#define RTD_RATE_HEAT  1.5f
#define RTD_RATE_QUIET 0.3f
#define RTD_AGREE_K    0.5f
#define RTD_RECENT_MS  5000

// Hold summary validity: saturated on more than 1/20 of the cycles, fewer
// than this many cycles averaged
#define SUMMARY_MIN_CYCLES 60

// A learning run's C_total is kept only between these multiples of k*P_real
#define C_TOTAL_MIN_FACTOR 0.5f
#define C_TOTAL_MAX_FACTOR 3.0f

static const char* const STATE_NAMES[] = {"IDLE", "PULSE", "SETTLE", "HOLD", "FAULT", "WATCH", "PRESTART"};

static const char* const CSV_HEADER = "t_s,T_degC,setpoint,duty_cmd,duty_del,state,T_room";

/* ---------------- state -------------------------------------------------
 * Gate: whether it is on, since when, and the true energised time of the
 * current pulse or hold cycle (on_accum_ms) and of the whole run.
 * Block: the last valid reading and its time.
 * --------------------------------------------------------------------- */
static HeaterState state = HeaterIdle;

static bool gate_state;
static uint32_t gate_on_since;
static uint32_t on_accum_ms;

static float block_temperature = NAN;
static uint32_t block_reading_ms;
static bool sensor_ok;

// Pulse: start temperature, on-time target, safety-read and log times
static float pulse_start_temperature;
static uint32_t pulse_target_ms;
static uint32_t pulse_check_ms;
static uint8_t pulse_count;
static uint32_t pulse_log_ms;
static uint32_t pulse_log_on_ms;

// Settle: start and sample times, windowed slope (K/s, signed) and the last
// measured cooling rate (K/s, magnitude)
static uint32_t settle_began_ms;
static uint32_t settle_sample_ms;
static float slope_reference_temperature;
static uint32_t slope_reference_ms;
static float slope_kps;
static bool slope_valid;
static float cool_slope_kps;

/* Run and hold:
 * hold_integral W; hold_delivered_sum the delivered duty over the averaging
 * window; run_start_temperature the block at 'start'; heatup_on_ms the run's
 * on-time when HOLD began; hold_error_sum |err| over the window;
 * hold_saturated_count cycles whose on-time hit the duty ceiling;
 * k_first_run k from the run's first pulse -- the least loss-contaminated
 * value, used for C_eff; t_handover_ms run time at which HOLD began;
 * t_reach_ms first reading within tol; run_max_temperature the highest
 * reading during PULSE/SETTLE/HOLD; t_last_out_ms last HOLD reading outside
 * tol. 0 = not yet. */
static uint32_t run_began_ms;
static uint32_t hold_began_ms;
static uint32_t hold_cycle_ms;
static float hold_integral;
static float hold_duty;
static uint32_t hold_on_ms;
static float hold_delivered_sum;
static uint32_t hold_delivered_count;
static float run_start_temperature = NAN;
static uint32_t run_on_ms;
static uint32_t heatup_on_ms;
static uint32_t watch_ms;
static float hold_error_sum;
static uint32_t hold_saturated_count;
static float k_first_run = NAN;
static uint32_t t_handover_ms;
static uint32_t t_reach_ms;
static float run_max_temperature = NAN;
static uint32_t t_last_out_ms;

/* Fast run: whether it is one, whether SETTLE is its post-pulse coast,
 * whether the pulse hit MAX_PULSE_MS before the cut, the cut temperature,
 * the previous in-pulse reading (for the rate), the reading the moment a
 * pulse ended and the highest since. Energy debt: modelled heat lost since
 * 'start' (J), integral of (T - T_amb) dt (K*s) and their previous reading;
 * the room temperature used for this run; the sum of T over the averaging
 * window; the filtered excess duty = heat still on its way to the sensor;
 * the largest post-cut rise of this run; the sum of the room temperature
 * over the averaging window. */
static bool run_fast;
static bool coast_active;
static bool fast_truncated;
static float fast_cut_temperature = NAN;
static float fast_previous_temperature = NAN;
static uint32_t fast_previous_ms;
static float settle_cut_temperature = NAN;
static float settle_peak = NAN;
static uint8_t coast_flat_count;
static float energy_loss_joules;
static float linear_integral;
static float integral_previous_temperature = NAN;
static uint32_t integral_previous_ms;
static float run_room = NAN;
static float hold_temperature_sum;
static float transit_excess;
static float run_post_rise;
static float hold_room_sum;
static bool run_room_live;

// Last idle / prestart read
static uint32_t idle_ms;

// 'status' took its own block reading
static bool status_fresh;

static char fault_message[72];

// Glitches rejected since boot, the last one's time and size
static uint32_t glitch_count, glitch_ms;
static float glitch_kelvin;

/* ---------------- logging --------------------------------------------- */

static void log_line(float temperature, float duty_command, float duty_delivered) {
    float seconds = (now_ms() - run_began_ms) / 1000.0f;
    float room = room_valid() ? room_temperature() : NAN;

    // The fast-run coast is a SETTLE internally; label it COAST in the log
    const char* label = (state == HeaterSettle && coast_active) ? "COAST" : STATE_NAMES[state];
    if(config.log_csv)
        out_printf("%.1f,%.3f,%.2f,%.4f,%.4f,%s,%.2f\n", seconds, temperature, config.setpoint, duty_command,
                   duty_delivered, label, room);
    else
        out_printf("%8.1f s  T %8.3f degC  err %+7.3f K  cmd %6.2f %%  del %6.2f %%"
                   "  room %6.2f\n",
                   seconds, temperature, config.setpoint - temperature, duty_command * 100.0f,
                   duty_delivered * 100.0f, room);
}

/* ---------------- gate control: every write to the heater goes through these two */

void heater_gate_begin(void) {
    gpio_set_level(PIN_HEATER, 0);
    gpio_config_t gate = {
        .pin_bit_mask = 1ULL << PIN_HEATER,
        .mode = GPIO_MODE_OUTPUT,
        .pull_up_en = GPIO_PULLUP_DISABLE,
        .pull_down_en = GPIO_PULLDOWN_DISABLE,
        .intr_type = GPIO_INTR_DISABLE,
    };
    gpio_config(&gate);
    gpio_set_level(PIN_HEATER, 0);
}

// No reading, no heat; at or above setpoint - INTERLOCK_MARGIN, no heat.
static void gate_on(void) {
    if(gate_state) return;
    if(!sensor_ok) return;
    if(block_temperature >= config.setpoint - INTERLOCK_MARGIN) return;
    gate_state = true;
    gate_on_since = now_ms();
    gpio_set_level(PIN_HEATER, 1);
}

// Adds the energised span to the pulse / hold-cycle and the run totals.
static void gate_off(void) {
    if(gate_state) {
        uint32_t span = now_ms() - gate_on_since;
        on_accum_ms += span;
        run_on_ms += span;
        gate_state = false;
    }
    gpio_set_level(PIN_HEATER, 0);
}

static void to_fault(const char* message) {
    gate_off();
    snprintf(fault_message, sizeof(fault_message), "%s", message);
    state = HeaterFault;
    out_printf("[FAULT] %s -- heater latched off, 'clearfault' to reset\n", fault_message);
}

/* ---------------- sensor ------------------------------------------------
 * Blanks the gate, waits out the electrical settling, takes a one-shot
 * conversion, then restores the gate if it was on. On-time accounting stays
 * exact because gate_on/gate_off bracket every energised interval.
 * --------------------------------------------------------------------- */

/* One MAX31865 conversion -> degC (cal_offset applied), with the
 * Callendar-Van Dusen inverse, valid above 0 degC. false on a fault, a rail
 * value or an impossible temperature; the reason is printed. Every outcome
 * is published for the optical stream's @rtd. */
static bool rtd_convert(float* temperature) {
    delay_ms(READ_DELAY_MS);

    // Blocks ~75 ms with the 50 Hz filter
    uint16_t raw = max31865_read_rtd();
    uint8_t fault = max31865_read_fault();

    if(fault) {
        max31865_clear_fault();
        rtd_publish(NAN, fault, false);
        out_printf("[RTD] fault 0x%02X\n", fault);
        return false;
    }
    if(raw == 0 || raw == 0x7FFF) {
        rtd_publish(NAN, 0xFF, false);
        out_printf("[RTD] rail reading -- check CS, Rref, 2-wire config\n");
        return false;
    }

    float resistance = ((float)raw / 32768.0f) * config.rref;
    float cvd_z1 = -CVD_A;
    float cvd_z2 = CVD_A * CVD_A - 4.0f * CVD_B;
    float cvd_z3 = 4.0f * CVD_B / config.rnom;
    float cvd_z4 = 2.0f * CVD_B;
    float result = (sqrtf(cvd_z2 + cvd_z3 * resistance) + cvd_z1) / cvd_z4 + config.cal_offset;

    if(isnan(result) || result < -50.0f || result > 400.0f) {
        rtd_publish(NAN, 0xFF, false);
        out_printf("[RTD] implausible value\n");
        return false;
    }
    rtd_publish(result, 0, true);
    *temperature = result;
    return true;
}

static void run_integrate(float temperature);

/* A block reading with the glitch filter: a reading that jumps more than
 * RTD_JUMP_K + rate * (time since the last reading) is converted again at
 * once (a false alarm only costs one re-read). Back near the last value ->
 * the first was a glitch and is dropped; close to the first -> the step is
 * real and kept; neither -> a third reading (back to normal: used, else the
 * median of the three). Each case is printed. The reading then feeds the
 * run's maximum and integrals or the drift history, and the over-
 * temperature latch. */
static bool read_block(float* out) {
    bool was_on = gate_state;
    if(was_on) gate_off();

    float temperature;
    if(!rtd_convert(&temperature)) {
        sensor_ok = false;
        return false;
    }

    uint32_t age = now_ms() - block_reading_ms;
    if(!isnan(block_temperature) && age <= RTD_RECENT_MS) {
        float rate = (state == HeaterPulse) ? RTD_RATE_HEAT : RTD_RATE_QUIET;
        float limit = RTD_JUMP_K + rate * age / 1000.0f;
        if(fabsf(temperature - block_temperature) > limit) {
            float second;
            if(!rtd_convert(&second)) {
                sensor_ok = false;
                return false;
            }
            if(fabsf(second - block_temperature) <= limit) {
                glitch_count++;
                glitch_ms = now_ms();
                glitch_kelvin = temperature - block_temperature;
                out_printf("[RTD] glitch rejected: %.3f degC (%+.2f K), re-read %.3f degC  [%lu since boot]\n",
                           temperature, temperature - block_temperature, second, (unsigned long)glitch_count);
                temperature = second;
            } else if(fabsf(second - temperature) <= RTD_AGREE_K) {
                out_printf("[RTD] step %+.2f K in %.1f s confirmed by re-read (%.3f / %.3f degC)\n",
                           second - block_temperature, age / 1000.0f, temperature, second);
                temperature = second;
            } else {
                float third;
                if(!rtd_convert(&third)) {
                    sensor_ok = false;
                    return false;
                }
                float median = (fabsf(third - block_temperature) <= limit)
                                   ? third
                                   : fmaxf(fminf(temperature, second), fminf(fmaxf(temperature, second), third));
                glitch_count++;
                glitch_ms = now_ms();
                glitch_kelvin = temperature - block_temperature;
                out_printf("[RTD] readings disagree: last %.3f, then %.3f / %.3f / %.3f degC -- %.3f used\n",
                           block_temperature, temperature, second, third, median);
                temperature = median;
            }
        }
    }

    block_temperature = temperature;
    block_reading_ms = now_ms();
    sensor_ok = true;
    bool heating_phase = state == HeaterPulse || state == HeaterSettle || state == HeaterHold;
    if(heating_phase && (isnan(run_max_temperature) || temperature > run_max_temperature))
        run_max_temperature = temperature;
    if(heating_phase) run_integrate(temperature);
    if(state == HeaterIdle || state == HeaterWatch || state == HeaterPrestart) drift_push(temperature);
    *out = temperature;

    if(temperature >= ABORT_TEMP_C) {
        to_fault("over-temperature abort");
        return true;
    }

    // gate_on re-checks the interlock
    if(was_on && state == HeaterPulse) gate_on();
    return true;
}

/* ---------------- derived quantities ----------------------------------- */

/* Gap at which the pulse loop must stop, from the cooling rate it measured
 * during the last settle. Before any settle has run, cool_slope is 0 and
 * this returns the floor. */
static float handover_gap(void) {
    float gap = cool_slope_kps * (SETTLE_MIN_MS / 1000.0f) * 2.0f;
    if(gap < HANDOVER_GAP_MIN) gap = HANDOVER_GAP_MIN;
    if(gap > HANDOVER_GAP_MAX) gap = HANDOVER_GAP_MAX;
    return gap;
}

/* k for the HOLD feedforward. duty = P_loss/P_real = |dT/dt| * C_eff/P_real,
 * so this needs k_true, NOT the drifted control k. k drifts upward through a
 * run because heat lost during a pulse inflates the measurement -- by 36 % at
 * 95 degC. Using the drifted value there commanded 90 % feedforward where
 * 47 % was correct, saturating the output. The first pulse of the run is the
 * least contaminated estimate available. */
static float k_for_loss(void) {
    return isnan(k_first_run) ? k_active() : k_first_run;
}

// Heat lost to the room at block temperature T, W, with this run's room
// temperature. Zero when no loss model is known.
static float loss_watts(float temperature) {
    if(config.r_ba <= 0.0f || isnan(run_room)) return 0.0f;
    float delta = temperature - run_room;
    if(delta <= 0.0f) return delta / config.r_ba;
    return delta / rba_at(delta);
}

/* Integrals over the run, updated at every controller reading:
 *   linear_integral    = integral of (T - T_amb) dt  -> learning run energy balance
 *   energy_loss_joules = integral of P_loss(T) dt    -> fast run energy debt */
static void run_integrate(float temperature) {
    uint32_t now = now_ms();
    if(!isnan(integral_previous_temperature) && !isnan(run_room)) {
        float seconds = (now - integral_previous_ms) / 1000.0f;
        linear_integral += 0.5f * ((temperature - run_room) + (integral_previous_temperature - run_room)) * seconds;
        energy_loss_joules += 0.5f * (loss_watts(temperature) + loss_watts(integral_previous_temperature)) * seconds;
    }
    integral_previous_temperature = temperature;
    integral_previous_ms = now;
}

// Heat capacity used for the energy debt: the measured total if the
// learning run produced one, else the value k implies (smaller).
static float debt_capacity(void) {
    return config.c_total > 0.0f ? config.c_total : k_active() * config.p_real;
}

// Energy still owed to the block, J. Positive while the slow parts lag.
//   debt = C * (T_set - T_start) + E_loss - E_delivered
static float debt_joules(void) {
    float needed = debt_capacity() * (config.setpoint - run_start_temperature);
    float delivered = (run_on_ms / 1000.0f) * config.p_real;
    return needed + energy_loss_joules - delivered;
}

/* Hold feedforward.
 *   FAST run:  duty_ff = P_loss(T_set) / P_real, with this run's room
 *              temperature and the learned loss law.
 *   LEARNING:  duty_ff = |dT/dt| * k   (unchanged, keeps runs comparable) */
static float hold_feedforward(void) {
    if(run_fast && config.r_ba > 0.0f) {
        float feedforward = loss_watts(config.setpoint) / config.p_real;
        return feedforward < 0.0f ? 0.0f : feedforward;
    }
    return cool_slope_kps * k_for_loss();
}

/* ---------------- phase entry ------------------------------------------ */

static void enter_hold(void);
static void print_energy(void);

static void enter_pulse(void) {
    float gap = config.setpoint - block_temperature;
    if(gap <= handover_gap()) {
        out_printf("[HANDOVER] gap %.3f K (threshold %.2f K) -- HOLD closes the rest\n", gap, handover_gap());
        enter_hold();
        return;
    }

    if(pulse_count >= MAX_PULSES) {
        to_fault("pulse limit reached without convergence");
        return;
    }

    float k = k_active();
    uint32_t pulse_ms = (uint32_t)(k * gap * (1.0f - config.margin) * 1000.0f);
    if(pulse_ms > MAX_PULSE_MS) pulse_ms = MAX_PULSE_MS;
    if(pulse_ms < PULSE_MIN_MS) {
        enter_hold();
        return;
    }

    pulse_start_temperature = block_temperature;
    pulse_target_ms = pulse_ms;
    pulse_check_ms = now_ms();
    pulse_log_ms = now_ms();
    pulse_log_on_ms = 0;
    on_accum_ms = 0;
    state = HeaterPulse;
    pulse_count++;

    out_printf("[PULSE %u] T %.2f  gap %.2f K  k %.3f s/K (%s)  t_on %.2f s\n", pulse_count, block_temperature, gap,
               k, k_is_learned() ? "learned" : "bound", pulse_ms / 1000.0f);
    gate_on();
}

/* FAST: one pulse, cut on the reading rather than settled in steps.
 *   cut_T  = setpoint - post_rise - fast_reserve
 * The on-time cap is the same energy budget as every other pulse, so even
 * if the cut never fires the block equilibrates below setpoint. */
static void enter_fast_pulse(void) {
    float gap = config.setpoint - block_temperature;
    fast_cut_temperature = config.setpoint - config.post_rise - config.fast_reserve;

    float k = k_active();
    uint32_t pulse_ms = (uint32_t)(k * gap * (1.0f - config.margin) * 1000.0f);
    fast_truncated = false;
    if(pulse_ms > MAX_PULSE_MS) {
        pulse_ms = MAX_PULSE_MS;
        fast_truncated = true;
    }

    pulse_start_temperature = block_temperature;
    pulse_target_ms = pulse_ms;
    pulse_check_ms = now_ms();
    pulse_log_ms = now_ms();
    pulse_log_on_ms = 0;
    fast_previous_temperature = block_temperature;
    fast_previous_ms = now_ms();
    on_accum_ms = 0;
    state = HeaterPulse;
    pulse_count++;

    out_printf("[FAST] T %.2f  gap %.2f K  cut at %.2f degC (setpoint - rise %.2f - reserve %.2f)\n",
               block_temperature, gap, fast_cut_temperature, config.post_rise, config.fast_reserve);
    out_printf("[FAST] energy cap %.1f s on-time  (k %.3f s/K)%s\n", pulse_ms / 1000.0f, k,
               fast_truncated ? "  -- capped at MAX_PULSE_MS, the pulse path finishes" : "");
    gate_on();
}

/* The reading at the moment the heater stopped is the reference for the
 * post-cut rise. If it fails, the last pulse reading is older and lower,
 * which overstates the rise -- the safe direction. */
static void enter_settle(void) {
    gate_off();
    state = HeaterSettle;
    float cut;
    bool cut_ok = read_block(&cut);
    settle_cut_temperature = cut_ok ? cut : block_temperature;
    if(state == HeaterFault) return;

    // First reading with the heater off
    if(cut_ok) log_line(cut, 0.0f, 0.0f);
    settle_peak = settle_cut_temperature;
    coast_flat_count = 0;
    settle_began_ms = now_ms();
    settle_sample_ms = now_ms();
    slope_reference_temperature = block_temperature;
    slope_reference_ms = now_ms();
    slope_kps = 0.0f;
    slope_valid = false;
    state = HeaterSettle;
    out_printf("[%s] delivered %.2f s  T_cut %.3f degC\n", coast_active ? "COAST" : "SETTLE", on_accum_ms / 1000.0f,
               settle_cut_temperature);
}

// The last pulse's on-time is discarded, else the first hold line reports
// it as a duty; everything before this was the heating phase.
static void enter_hold(void) {
    gate_off();
    on_accum_ms = 0;
    heatup_on_ms = run_on_ms;
    hold_delivered_sum = 0.0f;
    hold_delivered_count = 0;
    hold_error_sum = 0.0f;
    hold_saturated_count = 0;
    hold_temperature_sum = 0.0f;
    hold_room_sum = 0.0f;
    transit_excess = 0.0f;
    hold_began_ms = hold_cycle_ms = now_ms();
    hold_integral = 0.0f;
    hold_duty = 0.0f;
    hold_on_ms = 0;
    state = HeaterHold;
    t_handover_ms = now_ms() - run_began_ms;
    out_printf("[TIMING] handover to HOLD at %.1f s\n", t_handover_ms / 1000.0f);

    if(run_fast && config.r_ba > 0.0f)
        out_printf("[HOLD] duty_ff %.2f %%  (T_amb %.2f degC, R_ba %.2f K/W at %.1f K)"
                   "  energy debt %.0f J  (C %.1f J/K)\n",
                   hold_feedforward() * 100.0f, run_room, rba_at(config.setpoint - run_room),
                   config.setpoint - run_room, debt_joules(), debt_capacity());
    else
        out_printf("[HOLD] cool %.5f K/s  duty_ff %.2f %%  (k_loss %.3f s/K)\n", cool_slope_kps,
                   hold_feedforward() * 100.0f, k_for_loss());
}

/* ---------------- phase service ---------------------------------------- */

// Energised time of the current pulse so far, ms.
static uint32_t pulse_on_so_far(void) {
    return on_accum_ms + (gate_state ? (now_ms() - gate_on_since) : 0);
}

static void service_pulse(void) {
    if(pulse_on_so_far() >= pulse_target_ms) {
        enter_settle();
        return;
    }

    if(now_ms() - pulse_check_ms < PULSE_CHECK_MS) return;
    pulse_check_ms = now_ms();

    float temperature;
    if(!read_block(&temperature)) {
        to_fault("sensor lost during pulse");
        return;
    }
    if(state == HeaterFault) return;

    /* Log the reading. duty_del here = energised time since the previous
       pulse reading / elapsed time; just below 1.0 because each read blanks
       the gate for ~105 ms. */
    {
        uint32_t on_now = pulse_on_so_far();
        uint32_t span = now_ms() - pulse_log_ms;
        float delivered = span > 0 ? (on_now - pulse_log_on_ms) / (float)span : 0.0f;
        pulse_log_ms = now_ms();
        pulse_log_on_ms = on_now;
        log_line(temperature, 1.0f, delivered);
    }
    if(temperature >= config.setpoint - INTERLOCK_MARGIN) {
        out_printf("[PULSE] cut by interlock\n");
        enter_settle();
        return;
    }

    /* FAST cut. Reads come every PULSE_CHECK_MS, i.e. ~2 K apart at full
     * power, too coarse to cut on. Instead the rate between the last two
     * reads predicts when the reading will reach cut_T, and the on-time
     * target is shortened to end there. */
    if(coast_active) {
        float seconds = (now_ms() - fast_previous_ms) / 1000.0f;
        float rate = (seconds > 0.0f) ? (temperature - fast_previous_temperature) / seconds : 0.0f;
        fast_previous_temperature = temperature;
        fast_previous_ms = now_ms();
        if(temperature >= fast_cut_temperature) {
            out_printf("[FAST] cut at %.3f degC\n", temperature);
            enter_settle();
            return;
        }
        if(rate > 0.0f && temperature + rate * (PULSE_CHECK_MS / 1000.0f) >= fast_cut_temperature) {
            uint32_t on_now = pulse_on_so_far();
            uint32_t remaining = (uint32_t)((fast_cut_temperature - temperature) / rate * 1000.0f);
            if(on_now + remaining < pulse_target_ms) {
                pulse_target_ms = on_now + remaining;
                fast_truncated = false;
                out_printf("[FAST] T %.3f  rate %.3f K/s  -> cut in %.2f s\n", temperature, rate,
                           remaining / 1000.0f);
            }
        }
    }
}

/* SETTLE terminates when the post-pulse RISE has stopped, not when the
 * temperature is flat. Flat never happens: once the block has equalised it
 * is cooling, which no "flat enough" test can satisfy. */
static void service_settle(void) {
    if(now_ms() - settle_sample_ms < SETTLE_PERIOD_MS) return;
    settle_sample_ms = now_ms();

    // Stale reads with the heater off are not fatal
    float temperature;
    if(!read_block(&temperature)) return;
    if(state == HeaterFault) return;
    log_line(temperature, 0.0f, 0.0f);

    if(temperature > settle_peak) {
        settle_peak = temperature;
        coast_flat_count = 0;
    } else {
        coast_flat_count++;
    }

    /* FAST coast: no learning, no minimum time. Ends as soon as the reading
     * has stopped climbing, because HOLD must not add heat while the
     * cartridges are still releasing what the pulse put into them. A fast
     * run whose reading rose further after the cut than the stored value
     * raises it (safety ratchet), so the next cut comes earlier. */
    if(coast_active) {
        uint32_t elapsed = now_ms() - settle_began_ms;
        if(coast_flat_count < COAST_FLAT_N && elapsed < COAST_MAX_MS) return;
        coast_active = false;
        out_printf("[COAST] peak %.3f degC  (%+.3f K vs setpoint)  rise after cut %.3f K"
                   " (learned %.3f)  %.0f s\n",
                   settle_peak, settle_peak - config.setpoint, settle_peak - settle_cut_temperature,
                   config.post_rise, elapsed / 1000.0f);
        float rise = settle_peak - settle_cut_temperature;
        if(rise > config.post_rise + POST_RISE_RATCHET) {
            out_printf("[MODEL] post_rise raised %.3f -> %.3f K\n", config.post_rise, rise);
            config.post_rise = rise;
            config_save();
        }
        float gap = config.setpoint - temperature;
        if(fast_truncated && gap > FAST_MIN_GAP) {
            out_printf("[FAST] pulse was capped -- finishing with learned pulses\n");
            enter_pulse();
        } else {
            enter_hold();
        }
        return;
    }

    uint32_t window = now_ms() - slope_reference_ms;
    if(window >= SLOPE_WINDOW_MS) {
        slope_kps = (temperature - slope_reference_temperature) / (window / 1000.0f);
        slope_reference_temperature = temperature;
        slope_reference_ms = now_ms();
        slope_valid = true;
        if(slope_kps < 0.0f) cool_slope_kps = fabsf(slope_kps);
    }

    uint32_t elapsed = now_ms() - settle_began_ms;
    bool done = slope_valid && (slope_kps < SETTLE_RISE_STOP) && (elapsed > SETTLE_MIN_MS);
    bool timeout = elapsed > SETTLE_MAX_MS;
    if(!done && !timeout) return;
    if(timeout) out_printf("[SETTLE] timeout -- rise never stopped, check the sensor\n");

    /* LEARN:  k = t_on / dT   [s/K]
     * dT is corrected back to the end of the pulse, because the block loses
     * heat throughout the settle. Uncorrected, dT is understated and k comes
     * out too large. Over-correcting shortens pulses, which is safe. */
    float delta_raw = temperature - pulse_start_temperature;
    float delta_correction = cool_slope_kps * (elapsed / 1000.0f);
    float delta = delta_raw + delta_correction;

    // Post-cut rise, for the fast model: the largest over the run's long pulses
    if(on_accum_ms >= POST_RISE_MIN_ON_MS) {
        float rise = settle_peak - settle_cut_temperature;
        if(rise > run_post_rise) run_post_rise = rise;
        out_printf("[RISE] after cut %.3f K  (peak %.3f, cut %.3f)\n", rise, settle_peak, settle_cut_temperature);
    }

    /* Model learned: the plant is assumed unchanged, so pulses run in a
       fallback (warm start, capped fast pulse) do not move k. Otherwise k
       growth is capped per pulse, shrinking is free. */
    if(fast_ready()) {
        out_printf("[LEARN] frozen (model learned, 'reset' to relearn)\n");
    } else if(delta >= LEARN_MIN_DT) {
        float k_measured = (on_accum_ms / 1000.0f) / delta;
        if(isnan(k_first_run)) k_first_run = k_measured;
        float k_cap = k_active() * config.k_maxgrow;
        float k_new = (k_measured > k_cap) ? k_cap : k_measured;
        if(k_new < K_MIN_LEARNED) k_new = K_MIN_LEARNED;
        k_store(k_new);
        out_printf("[LEARN] dT %.2f K (raw %.2f + loss %.2f)  k_meas %.3f  k %.3f s/K%s\n", delta, delta_raw,
                   delta_correction, k_measured, config.k,
                   (k_measured > k_cap) ? "  (growth capped, will correct next pulse)" : "");
    } else {
        out_printf("[LEARN] skipped, dT %.2f K below threshold\n", delta);
    }

    out_printf("[SETTLED] T %.3f  gap %.3f K  settle %.0f s  cool %.4f K/s\n", temperature,
               config.setpoint - temperature, elapsed / 1000.0f, cool_slope_kps);

    if((config.setpoint - temperature) > handover_gap()) {
        enter_pulse();
    } else {
        out_printf("[HANDOVER] gap %.3f K (threshold %.2f K) -- HOLD closes the rest\n",
                   config.setpoint - temperature, handover_gap());
        enter_hold();
    }
}

/* Hold complete: the summary, the model completed from a learning run, then
 * WATCH. P_loss = duty_del * P_real [W], R_ba = dT_ambient / P_loss [K/W],
 * C_eff = k_first_run * P_real [J/K]; all three use p_real UNMODIFIED -- the
 * safety factor belongs to the bound, not to measurements. */
static void finish_hold(void) {
    out_printf("[HOLD] complete\n");
    if(hold_delivered_count > 0) {
        float mean_delivered = hold_delivered_sum / hold_delivered_count;

        // = run_room without a room sensor
        float room_mean = hold_room_sum / hold_delivered_count;
        float delta_ambient = config.setpoint - room_mean;
        float power_loss = mean_delivered * config.p_real;
        out_printf("---------------------------------------------\n");
        out_printf("[SUMMARY] duty_del    %.3f %%   over %u cycles (second half of hold)\n", mean_delivered * 100.0f,
                   (unsigned)hold_delivered_count);
        out_printf("[SUMMARY] P_real      %.2f W\n", config.p_real);
        out_printf("[SUMMARY] P_loss      %.3f W\n", power_loss);
        out_printf("[SUMMARY] dT_ambient  %.2f K   (setpoint %.2f - room %.2f, %s)\n", delta_ambient, config.setpoint,
                   room_mean, run_room_live ? "measured, mean of the window" : "start estimate");
        if(power_loss > 0.0f) out_printf("[SUMMARY] R_ba        %.2f K/W\n", delta_ambient / power_loss);
        float mean_error = hold_error_sum / hold_delivered_count;
        float duty_cap = (float)(HOLD_PERIOD_MS - HOLD_MIN_OFF_MS) / HOLD_PERIOD_MS;
        bool saturated = hold_saturated_count > hold_delivered_count / 20;
        bool too_short = hold_delivered_count < SUMMARY_MIN_CYCLES;
        bool off_target = mean_error > config.tol;
        if(saturated || too_short || off_target) {
            out_printf("[SUMMARY] *** P_loss and R_ba above are NOT VALID ***\n");
            if(saturated)
                out_printf("[SUMMARY]   duty hit the %.0f %% ceiling on %u of %u cycles -- the\n"
                           "[SUMMARY]   figure is that ceiling, not a measurement. P_loss is a\n"
                           "[SUMMARY]   LOWER BOUND; the heater cannot sustain this setpoint.\n",
                           duty_cap * 100.0f, (unsigned)hold_saturated_count, (unsigned)hold_delivered_count);
            if(too_short)
                out_printf("[SUMMARY]   only %u cycles averaged -- raise hold_s to 600 or more.\n",
                           (unsigned)hold_delivered_count);
            if(off_target)
                out_printf("[SUMMARY]   mean |error| %.3f K exceeds tol %.2f K -- the block was\n"
                           "[SUMMARY]   still converging, so this is not steady state.\n",
                           mean_error, config.tol);
        } else {
            out_printf("[SUMMARY] mean |err|   %.3f K   over the averaging window\n", mean_error);
        }
        if(!isnan(k_first_run))
            out_printf("[SUMMARY] C_eff       %.1f J/K  (k_pulse1 %.3f s/K)\n", k_first_run * config.p_real,
                       k_first_run);
        else
            out_printf("%s\n", run_fast ? "[SUMMARY] C_eff       n/a -- fast run, nothing learned"
                                        : "[SUMMARY] C_eff       n/a -- no pulse was large enough to learn from");
        out_printf("[TIMING]  handover   %.1f s\n", t_handover_ms / 1000.0f);
        if(t_reach_ms > 0) {
            out_printf("[TIMING]  within tol %.1f s  (first)\n", t_reach_ms / 1000.0f);
            out_printf("[TIMING]  last out   %.1f s  (last reading outside tol)\n", t_last_out_ms / 1000.0f);
        } else {
            out_printf("[TIMING]  within tol never reached\n");
        }
        if(!isnan(run_max_temperature))
            out_printf("[SUMMARY] peak T      %.3f degC  (setpoint %+.3f K)\n", run_max_temperature,
                       run_max_temperature - config.setpoint);
        print_energy();

        /* Complete the fast model from a LEARNING run: k is already stored,
         * R_ba and the post-cut rise come from this run. Saved immediately so
         * the next 'start' is fast. Only from a valid hold, and only while no
         * model exists -- a learned model is never overwritten except via
         * 'reset'. R_ba uses the start temperature as ambient, so the learning
         * run must start from a block at room temperature. */
        bool valid = !(saturated || too_short || off_target) && power_loss > 0.0f;

        /* Room temperature implied by this hold: the loss law solved for T_amb.
           A check on the start estimate; large differences mean the room
           changed or the block was not at room temperature at 'start'. */
        if(run_fast && valid && config.r_ba > 0.0f) {
            float room = room_mean;
            for(uint8_t iteration = 0; iteration < 6; iteration++)
                room = config.setpoint - power_loss * rba_at(config.setpoint - room);
            out_printf("[AMB]     room from hold %.2f degC  (%s %.2f)\n", room,
                       run_room_live ? "measured" : "start estimate", room_mean);
            if(fabsf(room - room_mean) > ROOM_HOLD_WARN_K)
                out_printf("[AMB]     note: heat loss here differs clearly from the learned model\n"
                           "[AMB]     (draught, outdoors, open enclosure). Control stays safe but the\n"
                           "[AMB]     approach is slower. Relearning here is optional, not required.\n");
        }

        /* Energy balance over the whole run up to now:
             C_total = (E_delivered - E_loss) / (T_hold - T_start)
             E_loss  = integral(T - T_amb) dt / R_ba
           The block is in equilibrium after the hold, so this counts every
           attached part. Block #2 by hand: 137 J/K vs k*P_real 134 J/K. */
        if(!run_fast && !fast_ready() && k_is_learned()) {
            if(valid && run_post_rise > 0.0f) {
                float resistance = delta_ambient / power_loss;
                float hold_mean = hold_temperature_sum / hold_delivered_count;
                float energy_delivered = (run_on_ms / 1000.0f) * config.p_real;
                float capacity = (energy_delivered - linear_integral / resistance) / (hold_mean - run_start_temperature);
                config.r_ba = resistance;
                config.rba_dT0 = delta_ambient;
                config.loss_n = 1.0f;
                config.post_rise = run_post_rise;
                if(capacity > C_TOTAL_MIN_FACTOR * k_active() * config.p_real &&
                   capacity < C_TOTAL_MAX_FACTOR * k_active() * config.p_real)
                    config.c_total = capacity;
                else
                    out_printf("[MODEL] C_total %.1f J/K implausible, not stored\n", capacity);
                out_printf("[MODEL] learned: k %.3f s/K  R_ba %.2f K/W  post_rise %.3f K"
                           "  C_total %.1f J/K (k*P %.1f)\n",
                           config.k, config.r_ba, config.post_rise, config.c_total, k_active() * config.p_real);
                config_save();
                model_source = "learned this session";
                out_printf("[MODEL] next 'start' uses the fast heat-up\n");
                if(config.c_total > 0.0f) {
                    fit_begin();
                    out_printf("[FIT] loss law: keep WATCH running for 60 min (ends by itself)\n");
                }
            } else {
                out_printf("[MODEL] not completed -- needs a valid hold and one pulse >= 5 s;"
                           " the next run learns again\n");
            }
        }
        out_printf("---------------------------------------------\n");
    }

    // Heater is off from here on. WATCH just reports the block temperature so
    // the free cool-down can be followed; 'stop' ends it.
    watch_ms = now_ms();
    drift_reset();
    state = HeaterWatch;
    out_printf("[WATCH] heater off, printing every %u s -- type 'stop' to end\n", (unsigned)(WATCH_PERIOD_MS / 1000));
}

/* Gate off-time is measured from gate_on_since, not from the start of the
 * cycle, because the cycle opens with a ~105 ms blanked read. */
static void service_hold(void) {
    if(gate_state && (now_ms() - gate_on_since) >= hold_on_ms) gate_off();
    if(now_ms() - hold_cycle_ms < HOLD_PERIOD_MS) return;

    hold_cycle_ms = now_ms();
    gate_off();

    // on_accum_ms holds the real energised time of the cycle just ended --
    // zero if the interlock refused it. This is the honest duty.
    float duty_delivered = on_accum_ms / (float)HOLD_PERIOD_MS;
    on_accum_ms = 0;

    float temperature;
    if(!read_block(&temperature)) return;
    if(state == HeaterFault) return;

    uint32_t in_hold = now_ms() - hold_began_ms;

    if(config.hold_s > 0 && in_hold > config.hold_s * 1000UL) {
        finish_hold();
        return;
    }

    /* Averaging window: the second half of the hold, by which point the block
     * has settled into the interlock band. Averaging every delivered cycle,
     * zeros included, is what gives an exact heat-loss figure. */
    bool in_window = config.hold_s > 0 && in_hold > config.hold_s * 500UL;
    if(in_window) {
        hold_delivered_sum += duty_delivered;
        hold_delivered_count++;
        hold_temperature_sum += temperature;
        hold_room_sum += run_room;
    }

    float error = config.setpoint - temperature;

    if(fabsf(error) > config.tol) t_last_out_ms = now_ms() - run_began_ms;
    if(t_reach_ms == 0 && error <= config.tol) {
        t_reach_ms = now_ms() - run_began_ms;
        out_printf("[TIMING] within tol (%.2f K) at %.1f s\n", config.tol, t_reach_ms / 1000.0f);
    }

    /* Conditional integration. Inside INTERLOCK_MARGIN of the setpoint the gate
     * is inhibited whatever the duty says, so the residual error cannot be
     * closed by integrating -- the term just winds up to its clamp and the
     * reported duty stops meaning anything. Freeze it in that band.
     * Fast runs: while the energy debt is still being repaid the integral
     * only acts within I_BAND_K of setpoint -- the debt does the approach, and
     * an integral wound up there would overshoot. Once the debt is closed it
     * acts at any error, so a lasting shortfall (draught, outdoors, weaker
     * supply) is always corrected. Its limit is 1.56 W plus the feedforward
     * power: a room losing up to twice the modelled heat is still held.
     * Learning runs keep the original integral (limit 1.56 W, always on). */
    bool debt_open = run_fast && config.r_ba > 0.0f && config.post_rise > 0.0f && in_hold < DEBT_MAX_MS &&
                     debt_joules() > 0.0f;
    float integral_limit = run_fast ? HOLD_I_LIMIT_W + hold_feedforward() * config.p_real : HOLD_I_LIMIT_W;
    bool integrate = temperature < config.setpoint - INTERLOCK_MARGIN &&
                     (!run_fast || !debt_open || fabsf(error) < I_BAND_K);
    if(integrate) hold_integral += HOLD_KI_W * error * (HOLD_PERIOD_MS / 1000.0f);
    if(hold_integral > integral_limit) hold_integral = integral_limit;
    if(hold_integral < -integral_limit) hold_integral = -integral_limit;

    // duty = feedforward + (P-term + I-term in W) / p_real
    hold_duty = hold_feedforward() + (HOLD_KP_W * error + hold_integral) / config.p_real;

    /* Energy debt (fast runs). Open until repaid, at most DEBT_MAX_MS.
     *
     * Power limit from the heat still in transit. Heat reaches the sensor with
     * a lag; after a long burn at full power the reading still rises by
     * post_rise. Modelled as a first-order lag on the excess duty (duty above
     * the loss-replacing feedforward):
     *     x_next = a*x + (1-a)*e,   a = exp(-1 s / tau_tr),  tau_tr = post_rise * k
     *     rise still to come  ~  x * post_rise
     * The excess e is limited so that x_next * RISE_FACTOR * post_rise does not
     * exceed (err + DEBT_OVER_K): heat already delivered in the last seconds
     * counts, not only the current cycle.
     * Without a limit block #2 read +0.34 K; with the debt closed at first
     * tolerance it fell 0.75 K below setpoint. */
    float feedforward_now = hold_feedforward();
    if(debt_open) {
        float debt = debt_joules();
        float transit_tau = config.post_rise * k_active();
        float decay = expf(-(HOLD_PERIOD_MS / 1000.0f) / transit_tau);
        float allowed_transit = (error + DEBT_OVER_K) / (RISE_FACTOR * config.post_rise);
        float allowed_excess = (allowed_transit - decay * transit_excess) / (1.0f - decay);
        float excess = hold_duty > feedforward_now ? hold_duty - feedforward_now : 0.0f;
        float debt_duty = debt / DEBT_TAU_S / config.p_real;
        if(debt_duty > allowed_excess - excess) debt_duty = allowed_excess - excess;
        if(debt_duty > DEBT_DUTY_MAX) debt_duty = DEBT_DUTY_MAX;
        if(debt_duty > 0.0f) hold_duty += debt_duty;
    }
    if(hold_duty < 0.0f) hold_duty = 0.0f;

    // On-time, capped to leave a clean read window; no heat at or above
    // setpoint (interlock)
    uint32_t max_on = HOLD_PERIOD_MS - HOLD_MIN_OFF_MS;
    hold_on_ms = (uint32_t)(hold_duty * HOLD_PERIOD_MS);
    if(hold_on_ms > max_on) hold_on_ms = max_on;
    if(temperature >= config.setpoint) hold_on_ms = 0;

    if(hold_on_ms > 0) gate_on();

    // Transit state: excess of what will actually be delivered this cycle
    if(run_fast && config.post_rise > 0.0f) {
        float decay = expf(-(HOLD_PERIOD_MS / 1000.0f) / (config.post_rise * k_active()));
        float excess = hold_on_ms / (float)HOLD_PERIOD_MS - feedforward_now;
        if(excess < 0.0f) excess = 0.0f;
        transit_excess = decay * transit_excess + (1.0f - decay) * excess;
    }

    // Validity bookkeeping, same window as the duty average above
    if(in_window) {
        hold_error_sum += fabsf(error);
        if(hold_on_ms >= max_on) hold_saturated_count++;
    }

    // One line per second
    log_line(temperature, hold_duty, duty_delivered);
}

/* WATCH: heater off, temperature only. Entered automatically when a hold
 * finishes, left with 'stop'. After a learning run it also fits the loss
 * law and ends by itself after 60 min. */
static void service_watch(void) {
    gate_off();
    if(now_ms() - watch_ms < WATCH_PERIOD_MS) return;
    watch_ms = now_ms();
    float temperature;
    if(!read_block(&temperature)) return;
    if(config.log_csv)
        log_line(temperature, 0.0f, 0.0f);
    else
        out_printf("[WATCH] %8.1f s  T %8.3f degC  room %6.2f\n", (now_ms() - run_began_ms) / 1000.0f, temperature,
                   room_valid() ? room_temperature() : NAN);

    if(!fit_active()) return;
    if(fit_add(temperature, run_room)) {
        fit_finalize();
        state = HeaterIdle;
        drift_reset();
        out_printf("[WATCH] learning complete -- idle\n");
    }
}

/* IDLE: heater off; the block is read every 2 s so its drift is known at
 * 'start'. Nothing is printed. */
static void service_idle(void) {
    gate_off();
    if(now_ms() - idle_ms < DRIFT_SAMPLE_MS) return;
    idle_ms = now_ms();
    float temperature;
    read_block(&temperature);
}

static void begin_run(float temperature);

/* PRESTART: 'start' arrived without 60 s of drift history (just powered
 * up, or a run just ended). Collect it, then start. */
static void service_prestart(void) {
    gate_off();
    if(now_ms() - idle_ms < DRIFT_SAMPLE_MS) return;
    idle_ms = now_ms();
    float temperature;
    if(!read_block(&temperature)) return;
    if(drift_count() >= DRIFT_MIN_COUNT) begin_run(temperature);
}

/* ---------------- reports ---------------------------------------------- */

/* Energy accounting for the run. E = P_real * t_on, where t_on is the total
 * time the gate was actually high. Reported in joules and watt-hours; the
 * latter is what a battery is sized in. */
static void print_energy(void) {
    float run_seconds = (now_ms() - run_began_ms) / 1000.0f;
    float energy_total = (run_on_ms / 1000.0f) * config.p_real;
    float energy_heatup = (heatup_on_ms / 1000.0f) * config.p_real;
    float energy_hold = energy_total - energy_heatup;
    out_printf("[ENERGY]  heat-up    %7.0f J  (%.2f Wh)  over %.0f s on-time\n", energy_heatup, energy_heatup / 3600.0f,
               heatup_on_ms / 1000.0f);
    out_printf("[ENERGY]  hold       %7.0f J  (%.2f Wh)  over %.0f s on-time\n", energy_hold, energy_hold / 3600.0f,
               (run_on_ms - heatup_on_ms) / 1000.0f);
    out_printf("[ENERGY]  total      %7.0f J  (%.3f Wh)\n", energy_total, energy_total / 3600.0f);
    if(run_seconds > 0.0f)
        out_printf("[ENERGY]  mean power %7.2f W   over %.0f s elapsed\n", energy_total / run_seconds, run_seconds);
}

static void print_status(void) {
    Outputs outputs = outputs_get();
    out_printf("---------------------------------------------\n");
    out_printf("state       %s%s%s\n", STATE_NAMES[state], state == HeaterFault ? "  -- " : "",
               state == HeaterFault ? fault_message : "");
    if(isnan(block_temperature))
        out_printf("T           no valid reading -- check the MAX31865 wiring\n");
    else
        out_printf("T           %.3f degC  (%s)\n", block_temperature,
                   status_fresh ? "read now" : "last controller reading, run in progress");
    out_printf("setpoint    %.2f degC   tol %.2f K\n", config.setpoint, config.tol);
    out_printf("mass_g      %.1f g\n", config.mass_g);
    out_printf("p_real      %.2f W   (bound assumes %.2f W, x%.2f safety)\n", config.p_real, p_assumed(), p_safety());
    out_printf("k_bound     %.3f s/K\n", k_bound());
    out_printf("k_active    %.3f s/K  (%s)\n", k_active(), k_is_learned() ? "learned" : "bound, not yet learned");
    out_printf("cool_slope  %.5f K/s\n", cool_slope_kps);
    out_printf("C_total     %.1f J/K   loss_n %.3f  (R_ba %.2f K/W at %.1f K)\n", config.c_total, config.loss_n,
               config.r_ba, config.rba_dT0);
    if(room_valid())
        out_printf("room        %.2f degC  (%s, raw %.2f, %u s old)\n", room_temperature(), ROOM_WHERE, room_raw(),
                   (unsigned)(room_age_ms() / 1000));
    else
        out_printf("room        no valid %s reading (%s) -- drift estimate used\n", ROOM_WHERE,
                   room_error()[0] ? room_error() : "not read yet");
    if(drift_count() >= 2 && !isnan(block_temperature))
        out_printf("drift       %+.4f K/min robust (%+.4f least squares) over %u s  -> room estimate %.2f degC\n",
                   drift_slope() * 60.0f, drift_slope_least_squares() * 60.0f,
                   (unsigned)((drift_count() - 1) * DRIFT_SAMPLE_MS / 1000),
                   drift_room_estimate(block_temperature, drift_slope()));
    if(glitch_count)
        out_printf("rtd         %lu glitch(es) rejected since boot, last %+.2f K, %lu s ago\n",
                   (unsigned long)glitch_count, glitch_kelvin, (unsigned long)((now_ms() - glitch_ms) / 1000));
    else
        out_printf("rtd         no glitches since boot\n");
    if(fast_ready())
        out_printf("mode        FAST%s  R_ba %.2f K/W  post_rise %.3f K  reserve %.2f K"
                   "  -> cut at %.2f degC\n",
                   config.fast_enable ? "" : " (disabled by 'set fast 0')", config.r_ba, config.post_rise,
                   config.fast_reserve, config.setpoint - config.post_rise - config.fast_reserve);
    else
        out_printf("mode        LEARNING  (k %s, R_ba %s, post_rise %s)\n", k_is_learned() ? "ok" : "missing",
                   config.r_ba > 0.0f ? "ok" : "missing", config.post_rise > 0.0f ? "ok" : "missing");
    out_printf("profile     #%u %s  (%s, model %s)\n", (unsigned)PROFILE_DEFS[profile_index].id,
               PROFILE_DEFS[profile_index].name, profile_source, model_source);
    out_printf("rref        %.1f ohm   cal_offset %+.3f K\n", config.rref, config.cal_offset);
    out_printf("pressure    XGZP6847D %s   span %.0f Pa (new chip)   K %.0f (old chip)\n", pressure_chip_name(),
               pressure_span(), pressure_k());
    out_printf("hold_s      %u s       log %s\n", (unsigned)config.hold_s, config.log_csv ? "csv" : "text");
    out_printf("handover    %.2f K     (adaptive, %.1f..%.1f K)  learn_min %.2f K\n", handover_gap(),
               HANDOVER_GAP_MIN, HANDOVER_GAP_MAX, LEARN_MIN_DT);
    out_printf("abort at    %.1f degC  (compile-time)\n", ABORT_TEMP_C);
    out_printf("outputs     heat %s   pump %s   stat %s   red %u %%   blue %u %%\n", gate_state ? "ON (run)" : "off",
               outputs.pump ? "ON" : "off", outputs.stat ? "ON" : "off", (unsigned)outputs.red,
               (unsigned)outputs.blue);
    out_printf("---------------------------------------------\n");
}

/* ---------------- run start -------------------------------------------- */

/* Starts a run. The room temperature comes from the room sensor, else from
 * the heater-off drift: a learning run needs the block at room temperature
 * (it measures R_ba against it); a fast run corrects for a block still
 * cooling or warming. */
static void begin_run(float temperature) {
    float slope = drift_slope();
    bool learning = !(fast_ready() && config.fast_enable && (config.setpoint - temperature) >= FAST_MIN_GAP);
    if(!fast_ready() && (config.hold_s == 0 || config.hold_s < LEARN_HOLD_MIN_S)) {
        state = HeaterIdle;
        out_printf("[START] refused: a learning run needs hold_s >= 1200 (1800 recommended) --\n"
                   "        a shorter hold is not yet steady and gives a wrong R_ba.\n");
        return;
    }
    if(!fast_ready() && fabsf(slope) > DRIFT_LEARN_LIMIT) {
        state = HeaterIdle;
        out_printf("[START] refused: block still drifting %+.3f K/min (limit %.3f) -- a learning run\n"
                   "        must start at room temperature. Wait and 'start' again.\n",
                   slope * 60.0f, DRIFT_LEARN_LIMIT * 60.0f);
        drift_report(12);
        return;
    }
    run_room_live = room_valid();
    if(run_room_live) {
        run_room = room_temperature();
        if(drift_count() >= DRIFT_MIN_COUNT)
            out_printf("[AMB] room %.2f degC (" ROOM_NAME ", measured)   drift estimate %.2f degC\n", run_room,
                       learning ? temperature : drift_room_estimate(temperature, slope));
        else
            out_printf("[AMB] room %.2f degC (" ROOM_NAME ", measured)\n", run_room);
        if(learning && fabsf(temperature - run_room) > ROOM_WARN_K)
            out_printf("[AMB] warning: block %.2f degC differs from room by %+.2f K although it is\n"
                       "      not drifting. Check that the room sensor is in free air, away from\n"
                       "      the block, the supply and the board. The run continues.\n",
                       temperature, temperature - run_room);
    } else {
        run_room = learning ? temperature : drift_room_estimate(temperature, slope);
        out_printf("[AMB] no room sensor -- drift %+.4f K/min over %u s  -> room %.2f degC%s\n", slope * 60.0f,
                   (unsigned)((drift_count() - 1) * DRIFT_SAMPLE_MS / 1000), run_room,
                   learning ? " (learning: start reading)" : "");
    }

    run_began_ms = now_ms();

    // One csv header per run; the t = 0 reading is logged as IDLE
    if(config.log_csv) out_printf("%s\n", CSV_HEADER);
    state = HeaterIdle;
    log_line(temperature, 0.0f, 0.0f);
    run_start_temperature = temperature;
    k_first_run = NAN;
    t_handover_ms = 0;
    t_reach_ms = 0;
    t_last_out_ms = 0;
    run_max_temperature = NAN;
    run_on_ms = 0;
    heatup_on_ms = 0;
    pulse_count = 0;
    cool_slope_kps = 0.0f;
    run_post_rise = 0.0f;
    energy_loss_joules = 0.0f;
    linear_integral = 0.0f;
    integral_previous_temperature = NAN;
    coast_active = false;
    fast_truncated = false;
    fit_cancel();
    run_fast = fast_ready() && config.fast_enable && (config.setpoint - temperature) >= FAST_MIN_GAP;
    if(temperature >= config.setpoint) {
        out_printf("[CMD] already at setpoint\n");
        enter_hold();
        return;
    }
    out_printf("[PROFILE] run uses #%u %s -- results are saved there\n", (unsigned)PROFILE_DEFS[profile_index].id,
               PROFILE_DEFS[profile_index].name);
    out_printf("[START] T %.2f  k %.3f s/K (%s)  mode %s\n", temperature, k_active(),
               k_is_learned() ? "learned" : "bound",
               run_fast ? "FAST"
                        : (fast_ready() ? "pulse path (gap below fast minimum or fast off)" : "LEARNING"));
    drift_reset();
    if(run_fast) {
        coast_active = true;
        enter_fast_pulse();
    } else {
        enter_pulse();
    }
}

/* ---------------- public ----------------------------------------------- */

void heater_begin(void) {
    max31865_begin();
    max31865_enable_50hz(config.filt50);
}

void heater_service(void) {
    // During a run the room value follows the sensor
    bool accepted = room_service(gate_state && state == HeaterHold, run_room_live);
    bool running = state == HeaterPulse || state == HeaterSettle || state == HeaterHold || state == HeaterWatch;
    if(accepted && run_room_live && running) run_room = room_temperature();

    // State-independent guards
    if(gate_state && (now_ms() - block_reading_ms) > FRESH_READING_MS) to_fault("no fresh reading while energised");
    if(gate_state && (now_ms() - gate_on_since) > MAX_GATE_HIGH_MS) to_fault("gate high beyond guard time");

    switch(state) {
    case HeaterPulse:
        service_pulse();
        break;
    case HeaterSettle:
        service_settle();
        break;
    case HeaterHold:
        service_hold();
        break;
    case HeaterWatch:
        service_watch();
        break;
    case HeaterIdle:
        service_idle();
        break;
    case HeaterPrestart:
        service_prestart();
        break;
    case HeaterFault:
        gate_off();
        break;
    }
}

HeaterState heater_state(void) {
    return state;
}

const char* heater_state_name(void) {
    return STATE_NAMES[state];
}

float heater_temperature(void) {
    return block_temperature;
}

bool heater_sensor_ok(void) {
    return sensor_ok;
}

bool heater_run_active(void) {
    return state == HeaterPulse || state == HeaterSettle || state == HeaterHold || state == HeaterPrestart;
}

bool heater_run_fast(void) {
    return run_fast;
}

uint32_t heater_hold_elapsed_s(void) {
    return state == HeaterHold ? (now_ms() - hold_began_ms) / 1000 : 0;
}

const char* heater_fault_message(void) {
    return state == HeaterFault ? fault_message : "";
}

void heater_go_idle(void) {
    gate_off();
    state = HeaterIdle;
}

// Energy only for a run cut short. Leaving WATCH is not a run ending --
// the summary already printed it.
void heater_stop(void) {
    bool was_watching = state == HeaterWatch;
    if(was_watching && fit_active()) fit_finalize();
    gate_off();
    state = HeaterIdle;
    out_printf("[CMD] stopped\n");
    if(run_on_ms > 0 && !was_watching) print_energy();
}

/* The drift history is needed for a learning run (it must start from a
 * block at rest) and as the room estimate when there is no sensor. */
void heater_start(void) {
    if(state == HeaterFault) {
        out_printf("[CMD] clear the fault first\n");
        return;
    }
    if(state != HeaterIdle && state != HeaterWatch) {
        out_printf("[CMD] already running, 'stop' first\n");
        return;
    }
    if(state == HeaterWatch && fit_active()) fit_finalize();
    float temperature;
    if(!read_block(&temperature)) {
        out_printf("[CMD] no sensor, refusing to start\n");
        return;
    }
    if(state == HeaterFault) return;
    if(drift_count() < DRIFT_MIN_COUNT && (!fast_ready() || !room_valid())) {
        state = HeaterPrestart;
        out_printf("[START] measuring heater-off drift for room temperature, ~%u s\n",
                   (unsigned)((DRIFT_MIN_COUNT - drift_count()) * DRIFT_SAMPLE_MS / 1000));
        return;
    }
    begin_run(temperature);
}

// During a run the controller reads every 1-2 s itself, and an extra read
// here would cut short a heater on-time, so the last reading is shown.
void heater_status(void) {
    bool idle_like =
        state == HeaterIdle || state == HeaterWatch || state == HeaterPrestart || state == HeaterFault;
    status_fresh = false;
    if(idle_like) {
        float temperature;
        status_fresh = read_block(&temperature);
    }
    print_status();
}

void heater_reset_model(void) {
    k_invalidate("explicit reset");
    cool_slope_kps = 0.0f;
    out_printf("[CMD] learned state cleared ('save' to persist)\n");
}

void heater_clear_fault(void) {
    gate_off();
    fault_message[0] = 0;
    state = HeaterIdle;
    out_printf("[CMD] fault cleared\n");
}

void heater_calibrate(float actual) {
    float temperature;
    if(!read_block(&temperature)) {
        out_printf("[CMD] no reading\n");
        return;
    }
    config.cal_offset += (actual - temperature);
    out_printf("[CAL] cal_offset = %+.3f K  ('save' to persist)\n", config.cal_offset);
}

void heater_monitor(void) {
    float temperature;
    if(read_block(&temperature))
        out_printf("T = %.3f degC   room = %.2f degC\n", temperature, room_valid() ? room_temperature() : NAN);
    pressure_print();
}

void heater_select_profile(const char* argument) {
    if(state != HeaterIdle && state != HeaterWatch) {
        out_printf("[CMD] not during a run -- 'stop' first\n");
        return;
    }
    if(fit_active()) {
        out_printf("[CMD] the loss-law fit for #%u %s is still running; it ends by itself or\n"
                   "      with 'stop' (the result is saved to #%u first)\n",
                   (unsigned)PROFILE_DEFS[profile_index].id, PROFILE_DEFS[profile_index].name,
                   (unsigned)PROFILE_DEFS[profile_index].id);
        return;
    }
    if(strcmp(argument, "default") == 0) {
        profile_restore_default();
        return;
    }
    int index = profile_find(atoi(argument));
    if(argument[0] == 0 || index < 0) {
        out_printf("[CMD] unknown profile id -- 'profile' lists them\n");
        return;
    }
    if(state == HeaterWatch) heater_go_idle();
    profile_activate((uint8_t)index, "command");
}

void heater_log_csv(bool csv) {
    config.log_csv = csv;
    if(csv)
        out_printf("%s\n", CSV_HEADER);
    else
        out_printf("[CMD] text logging\n");
}
