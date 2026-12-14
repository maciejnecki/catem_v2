/* ===========================================================================
 * block_heater.ino
 *
 * Energy-budget controller for an aluminium block (block #2: 96.75 g,
 * cartridge pair #2: 6.28 ohm at the terminal, 24 V), PT1000 via MAX31865
 * on software SPI, cartridge heaters switched by an AOD4184 MOSFET module
 * from an ESP32-C6.
 *
 * CONTROL BOARD rev 2.8 PIN MAP (2026-11)
 *   The pins below match the ESP32-C6 control board. Heater: IO10 -> UCC27511
 *   -> 2x IPD50N06S4L-12. MAX31865 on the board: CS IO20, MOSI IO22, MISO IO23,
 *   SCK IO21 (DRDY on IO19, not used here). TMP117 on J11: SDA IO18, SCL IO1.
 *   Pressure sensor U6 (XGZP6847D) on the same I2C bus: new chip at 0x58 or
 *   old chip at 0x6D, detected automatically; read by 'monitor'.
 *   Pump enable IO11, STAT LED IO2, red/blue LEDs IO0/IO7 (J12): off at boot,
 *   switched by hand from the serial monitor ('pump', 'stat', 'red', 'blue',
 *   'out'). The pump speed itself is set with trimpot RV3 on the board.
 *   Do NOT flash an older pin map onto a DevKit that sits in the board: the
 *   old CS 10 / MOSI 11 are the heater and pump enables there.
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
 *   (6 V supply, real power 19.5 W, bare block
 * suspended in air, setpoint 40 degC)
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
 *   Hold PI gains are now expressed in WATTS and divided by p_real, so the
 *   hold behaves identically at any heater power. The values reproduce the
 *   tuning validated at 6 V / 19.5 W. Duty-based gains would have made the
 *   hold 4x more aggressive at ~78 W.
 *   The summary now prints heat-up timing and the peak reading of the run.
 *
 * FAST HEAT-UP (2026-10)
 *   Two modes, chosen automatically at 'start':
 *   LEARNING  (nothing learned, or after 'reset'): the original sequence,
 *             pulses with settles. It now also records the post-cut rise
 *             (how far the reading keeps climbing after the heater stops)
 *             and, at the end of a valid hold, R_ba. Both are saved to NVS
 *             automatically together with k.
 *   FAST      (model learned): ONE continuous full-power pulse, cut when
 *             the reading reaches  setpoint - post_rise - fast_reserve,
 *             then a coast until the reading stops rising, then HOLD.
 *             No settles, no learning: the plant is assumed unchanged.
 *             Hold feedforward comes from the learned loss model and the
 *             room temperature estimate (see ROBUSTNESS UPDATE).
 *   The energy budget k*gap*(1-margin) still caps the fast pulse, so the
 *   equilibrium temperature stays below setpoint whatever the sensor says.
 *
 * ROBUSTNESS UPDATE (2026-10, CFG_VERSION 5)
 *   Room temperature: never assumed equal to the start reading. While idle
 *   the block is read every 2 s; at 'start' the drift of the last 60-120 s
 *   gives the room temperature from the learned cooling time constant
 *       T_amb = T + tau(T - T_amb) * dT/dt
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
 *   the first entry, first entry 58-104 s. NOT yet run on the hardware.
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
 *   below 0.03 K/min. The drift is now the robust (Theil-Sen) slope: the
 *   median of the slopes between all pairs of readings at least 20 s apart,
 *   so one bad reading cannot block a start. 'drift' prints both slopes,
 *   readings that sit more than 0.10 K off the trend, and the newest 30
 *   readings; a refused start prints the same with the newest 12.
 *
 * ROOM SENSOR (2026-11: TMP117 by default, DS18B20 still selectable)
 *   ROOM_SENSOR_TMP117 1: TMP117 on I2C, control board J11: SDA IO18,
 *   SCL IO1, address 0x48 (ADD0 to GND). The board has 4.7 kohm pull-ups.
 *   (Before the control board: SDA GPIO 3, SCL GPIO 2.)
 *   The chip converts continuously (8 averages, one result per second); the
 *   firmware reads the result register every 5 s (well under 1 ms of bus
 *   time). Device ID 0x117 is checked at boot. ALERT is not used.
 *   ROOM_SENSOR_TMP117 0: DS18B20 on GPIO 3 (on the board: J9 IO3)
 *   (1-Wire, 4.7 kohm pull-up to 3.3 V, VDD powered, not parasite). First
 *   reading at boot (blocking ~0.8 s, heater off), then every 5 s without blocking: a conversion is
 *   started, the result is fetched 0.8 s later (about 8 ms of bus time).
 *   Readings are CRC-checked.
 *   Both: smoothed with a 20 s filter. Only a lost sensor is announced; the
 *   room value itself is in 'status' and in every log line.
 *   'status' reads the block fresh whenever no run is active.
 *   With a valid sensor reading:
 *     - every run uses the MEASURED room temperature, not the drift estimate;
 *     - the room value follows the sensor during the run (feedforward,
 *       energy debt, learning-run R_ba and C_total, WATCH loss-law fit);
 *     - R_ba uses the mean room temperature of the averaging window;
 *     - a fast run starts at once (no 60 s drift collection).
 *   A learning run still requires a block that has stopped drifting.
 *   Without a sensor, or after 30 s without a valid reading, the firmware
 *   falls back to the drift estimate exactly as before and says so.
 *   No stored field changed: CFG_VERSION stays 5, a learned model is kept.
 *
 * MANUAL HEATER (2026-11)
 *   'heat on' / 'heat off' / 'heat' (toggle) switch the cartridges by hand,
 *   outside a run. State MANUAL: the block is read every second and printed,
 *   the heater runs at full power between reads. The heater switches itself
 *   off and stays off (until the next 'heat on') when
 *     - the reading reaches setpoint - INTERLOCK_MARGIN (same interlock as
 *       every run),
 *     - one 'heat on' has delivered MANUAL_MAX_ON_MS of on-time,
 *     - the sensor gives no valid reading.
 *   ABORT_TEMP_C still latches a FAULT. MANUAL keeps printing until
 *   'heat off' or 'stop'. 'heat off' also ends a running controller run.
 *   Allowed from IDLE or WATCH only, not during a run or a fault.
 *
 * LOGGING (2026-10)
 *   Every reading the controller takes during a run is logged: PULSE every
 *   2 s, the reading at heater cut-off, SETTLE/COAST and HOLD every 1 s,
 *   WATCH every 2 s. In 'log csv' mode all of them use the same columns,
 *       t_s,T_degC,setpoint,duty_cmd,duty_del,state,T_room
 *   (T_room is nan without a room sensor) and the header is repeated at
 *   every 'start'. Event lines ([FAST], [HOLD] ...) are interleaved and
 *   always begin with '['; data lines always begin with a digit.
 *
 *   'reset' discards the whole learned model (k, R_ba, post_rise, c_total,
 *   loss law) together.
 *
 * CALIBRATION PROFILES (2026-10)
 *   One profile per heater setup (block + cartridges + vial). A profile
 *   holds rref, cal_offset, mass_g, p_real and the learned model (k, R_ba,
 *   post_rise, c_total, rba_dT0, loss_n). Setpoint, hold_s, fast_reserve,
 *   log mode etc. are shared by all profiles.
 *   'profile'        lists the profiles, '*' marks the active one
 *   'profile <id>'   activates one (e.g. 'profile 3'), only while idle
 *   'profile default' puts the compiled values of the active profile back
 *   'export'         prints the active profile as a PROFILE_DEFS line
 *   The active profile is remembered across reboots. Everything the
 *   firmware learns or saves goes into the profile that was active when the
 *   run started: the learning run's model, the WATCH loss-law fit, a
 *   post_rise raised by a fast run, and any 'save'. Switching is refused
 *   during a run and while the loss-law fit is still running.
 *   Each profile starts from its line in PROFILE_DEFS. Once it has been
 *   saved, the NVS copy is used instead. A new setup: add a line with k,
 *   R_ba and post_rise 0, activate it, 'start' -> learning run.
 *   First boot after updating from an older firmware: a stored model whose
 *   mass_g and p_real match a profile is copied into that profile (exact
 *   values), and that profile becomes active.
 *   A profile is only valid for the hardware it was learned on. Rewiring
 *   the ESP does not change it; a mechanical or electrical change on the
 *   heater side does ('reset', then a learning run).
 *
 * UNVERIFIED
 *   1. ABORT_TEMP_C is a latch, not a target. Set it from the assay
 *      denaturation point and the vial plastic, whichever is lower.
 *   2. Vial assumed seated in the block from the start of the run.
 *   3. Block-to-liquid offset not yet measured.
 *   4. cal_offset still 0.000 -- the sensor has never been calibrated, so
 *      every absolute temperature above carries Class AA tolerance.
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

#include <Adafruit_MAX31865.h>
#include <Preferences.h>
#include <algorithm>          // std::nth_element for the robust drift slope
#include "driver/gpio.h"       // ESP-IDF GPIO, part of the ESP32 Arduino core

/* Room sensor: 1 = TMP117 (I2C), 0 = DS18B20 (1-Wire). */
#define ROOM_SENSOR_TMP117 1
#include <Wire.h>                // I2C: TMP117 (J11) and pressure sensor U6

/* ---------------- pin map --------------------------------------------- */
/* Control board rev 2.8. Old breadboard pins in brackets. */
#define PIN_CS      20   // MAX31865 CS    [was 10 -- now the heater enable!]
#define PIN_MOSI    22   // SPI MOSI       [was 11 -- now the pump enable!]
#define PIN_MISO    23   // SPI MISO       [was 6  -- now the J10 chip select]
#define PIN_SCK     21   // SPI SCLK       [was 7  -- now the blue LED on J12]
#define PIN_HEATER  10   // HEAT_EN -> UCC27511 gate driver  [was 19 -- now MAX31865 DRDY]
#define PIN_PUMP    11   // PUMP_EN, held LOW here: pump control wire at 0 V
#define PIN_J10_CS   6   // J10 light-detector CS, held HIGH (deselected)
#define PIN_STAT     2   // green STAT LED (via R26), high = on
#define PIN_LED_RED  0   // J12 RED channel (2N7002 gate), high = on, PWM ok
#define PIN_LED_BLUE 7   // J12 BLUE channel (2N7002 gate), high = on, PWM ok
#define PIN_SDA     18   // I2C SDA: TMP117 (J11), pressure sensor U6, J9  [was 3]
#define PIN_SCL      1   // I2C SCL                                       [was 2]
                         // neither is a strapping pin (C6 strapping pins: 4, 5, 8, 9, 15)
#define XGZ_ADDR    0x6D // pressure sensor U6, XGZP6847D old chip (new chip: 0x58)
#if ROOM_SENSOR_TMP117
#define TMP117_ADDR 0x48 // ADD0 to GND; 0x49 VCC, 0x4A SDA, 0x4B SCL
#define ROOM_NAME   "TMP117"
#define ROOM_WHERE  "TMP117 on I2C 0x48, SDA IO18, SCL IO1"
#else
#define PIN_ROOM     3   // DS18B20 DQ on J9 (IO3), 4.7 kohm pull-up to 3.3 V needed
                         // at the sensor. Not a strapping pin (C6: 4, 5, 8, 9, 15)
#define ROOM_NAME   "DS18B20"
#define ROOM_WHERE  "DS18B20 on IO3 (J9)"
#endif

Adafruit_MAX31865 sensor = Adafruit_MAX31865(PIN_CS, PIN_MOSI, PIN_MISO, PIN_SCK);
Preferences prefs;

/* ---------------- fixed physical constants ---------------------------- */
static const float CP_AL = 897.0f;      // J/(kg*K), aluminium
static const float CVD_A = 3.9083e-3f;  // 1/degC
static const float CVD_B = -5.775e-7f;  // 1/degC^2

/* ---------------- hard safety limits (not user-settable) -------------- */
static const float    ABORT_TEMP_C     = 72.0f;   // degC, latch
/* Block #2 (96.75 g) needs ~60-65 s of full power from room temperature to
 * 70 degC [estimate]. 60 s would truncate the fast pulse. The energy budget,
 * not this cap, is what prevents overshoot; this only bounds a fault. */
static const uint32_t MAX_PULSE_MS     = 90000;   // longest legitimate pulse
static const uint32_t MAX_GATE_HIGH_MS = 95000;   // continuous-on guard
static const uint8_t  MAX_PULSES       = 16;      // non-convergence guard
static const float    INTERLOCK_MARGIN = 0.05f;   // K below setpoint, gate inhibited

/* P_SAFETY: the user enters the MEASURED heater power as p_real. The safety
 * bound on k must assume the heater is at least this much stronger than
 * measured, because assumed power above real power is what makes every
 * first pulse undershoot. The factor covers:
 *   supply voltage +5 %  -> power +10 %   (P scales as V squared) [ASSUMPTION]
 *   meter error on V and I, combined    ~3 %                       [ASSUMPTION]
 * Hot cartridges draw slightly LESS than cold, which only adds margin.
 * Compile-time on purpose: a value below 1.0 would invert the guarantee,
 * so it must not be reachable from the serial port. */
static const float    P_SAFETY         = 1.15f;

/* Bumped whenever the meaning of a stored field changes. A stored config
 * with a different version is discarded and defaults are used. */
static const uint16_t CFG_VERSION      = 5;   // 5: c_total, loss law, room-temperature estimate
static const uint32_t SERIAL_WAIT_MS   = 2000;    // bounded, and only after gate low

/* ---------------- CALIBRATION PROFILES -----------------------------------
 * One line per heater setup. id is what you type after 'profile'. These are
 * the starting values; once a profile has been saved, its NVS copy is used.
 * A line with k, R_ba or post_rise 0 has no model yet: the first 'start'
 * with it active is a learning run, and the result is saved into it.
 * 'export' prints the active profile in exactly this format.
 * ------------------------------------------------------------------------ */
struct ProfileDef {
  uint8_t     id;
  const char *name;
  float rref, cal_offset, mass_g, p_real;            // ohm, K, g, W
  float k, r_ba, post_rise, c_total, rba_dT0, loss_n; // s/K, K/W, K, J/K, K, -
};
static const ProfileDef PROFILE_DEFS[] = {
  // Series 2026-11: all blocks with the same cartridge pair (6.23 ohm at the
  // MOSFET terminal, changed 2026-11-16) and the same PT1000 (ice-point
  // cal_offset +0.716 K). p_real 92.5 W is the CALCULATED cold value
  // 24^2 / 6.23 ohm and errs high (safe) -- replace it with the measured
  // V (across the cartridges) * I under load. Models are empty: every block
  // relearns.
  // rref 4293 ohm: R24 on the control board, measured (2026-11-30). cal_offset
  // +0.716 K was found with the old breakout and must be re-checked on the board.
  // id  name        rref     cal      mass_g  p_real  k     R_ba  post_rise c_total rba_dT0 loss_n
  {  1, "block #1", 4293.0f, 0.716f,  68.0f,  92.5f,  0.0f, 0.0f, 0.0f,     0.0f,   0.0f,   1.0f },
  {  2, "block #2", 4293.0f, 0.716f,  96.75f, 92.5f,  0.0f, 0.0f, 0.0f,     0.0f,   0.0f,   1.0f },
  {  3, "block #3", 4293.0f, 0.716f,  81.44f, 92.5f,  0.0f, 0.0f, 0.0f,     0.0f,   0.0f,   1.0f },
  {  4, "block #4", 4293.0f, 0.716f,  68.79f, 92.5f,  0.0f, 0.0f, 0.0f,     0.0f,   0.0f,   1.0f },
};
static const uint8_t PROFILE_N          = sizeof(PROFILE_DEFS) / sizeof(PROFILE_DEFS[0]);
static const uint8_t PROFILE_DEFAULT_ID = 3;   // active on a fresh ESP
static const uint16_t PROF_VERSION      = 1;

/* Stored (NVS) form of a profile. Defined here, before the first function,
 * because the Arduino IDE inserts its automatic function prototypes in
 * front of the first function -- a type used in a prototype must exist
 * by then. */
struct ProfileData {
  uint16_t version;
  float rref, cal_offset, mass_g, p_real;
  float k, r_ba, post_rise, c_total, rba_dT0, loss_n;
};


/* Where the model in use came from; shown in 'status'. */
const char *model_src = "none";

/* ---------------- timing ----------------------------------------------
 * SLOPE_WINDOW_MS matters more than it looks. One ADC count is 0.034 K, so
 * a slope over 1 s resolves no better than 0.034 K/s -- coarser than the
 * cooling rate being measured. Over 10 s the resolution is 0.0034 K/s.
 * -------------------------------------------------------------------- */
static const uint16_t READ_DELAY_MS    = 30;      // electrical blanking before a read
static const uint32_t PULSE_CHECK_MS   = 2000;    // safety read interval during a pulse
static const uint32_t SETTLE_MIN_MS    = 20000;
static const uint32_t SETTLE_MAX_MS    = 120000;
static const uint32_t SLOPE_WINDOW_MS  = 10000;   // span over which slope is measured
static const float    SETTLE_RISE_STOP = 0.005f;  // K/s, below this the rise is over
static const uint32_t HOLD_PERIOD_MS   = 1000;
static const uint32_t HOLD_MIN_OFF_MS  = 250;     // guarantees a clean read window
static const uint32_t WATCH_PERIOD_MS  = 2000;    // post-run temperature print interval

/* LEARN_MIN_DT was 5.0 K. In the first real run the opening pulse hit the
 * growth cap, every later pulse then fell below 5 K, and k could never be
 * corrected -- it stayed 19 % under the truth for the entire run. At 2.0 K
 * the quantisation error is still below 2 % of the measurement. */
static const float    LEARN_MIN_DT     = 2.0f;    // K, below this a pulse teaches nothing

/* PULSE hands over to HOLD before the loop can stall. Each cycle gains
 * gap*(1-margin) and loses |dT/dt|*t_settle, so the loop has a fixed point at
 *      gap_stall = |dT/dt| * t_settle / (1 - margin)
 * and cannot get below it. A fixed 1.0 K threshold worked at 65 degC by
 * 45 mK and failed outright at 95 degC, where the cooling rate is higher.
 * The threshold therefore scales with the measured cooling rate: two
 * settles' worth of cooling, floored and capped. HOLD has no settle phase,
 * so it closes whatever remains, under an interlock that still forbids
 * energising at or above setpoint. */
static const float    HANDOVER_GAP_MIN = 1.0f;    // K
static const float    HANDOVER_GAP_MAX = 5.0f;    // K

/* ---------------- fast heat-up ----------------------------------------
 * FAST_MIN_GAP: below this gap the single pulse would be too short to reach
 *   the steady heating ramp the post-cut rise was learned on, so a warm
 *   block falls back to the learned pulse/settle path.
 * FAST_RESERVE_MIN: lower limit on the user-settable reserve.
 * COAST_FLAT_N: consecutive 1 s readings not above the running maximum that
 *   count as "the rise is over".
 * POST_RISE_MIN_ON_MS: only pulses at least this long teach the post-cut
 *   rise; shorter ones never reach the steady ramp.
 * -------------------------------------------------------------------- */
static const float    FAST_MIN_GAP        = 10.0f;   // K
static const float    FAST_RESERVE_MIN    = 0.3f;    // K
static const uint8_t  COAST_FLAT_N        = 3;
static const uint32_t COAST_MAX_MS        = 60000;
static const uint32_t POST_RISE_MIN_ON_MS = 5000;

/* Energy debt (fast runs only). One long pulse leaves the slow parts (vial,
 * screws, mounting) further behind than three settled pulses do, and the
 * hold PI alone repays that slowly. HOLD therefore adds
 *     P_debt = debt / DEBT_TAU_S,  tapered to 0 as err -> 0 over DEBT_TAPER_K
 *     debt   = k*P_real*(T_set - T_start) + E_loss - E_delivered      [J]
 * k*P_real is the learned heat capacity, E_loss the estimated loss to the
 * room since 'start'. The taper and the interlock keep the reading from
 * being pushed past setpoint while the debt is repaid. */
static const float    DEBT_TAU_S          = 20.0f;   // s
static const float    DEBT_DUTY_MAX       = 0.40f;   // duty
/* DEBT_OVER_K 0 and RISE_FACTOR 1.25 chosen in simulation on three plant
 * models fitted to / bracketing block #2, rooms 10-40 degC, cold and warm
 * starts: highest reading 64.998 degC, never outside +-0.2 K after the first
 * entry. RISE_FACTOR 1.0 read 65.100; DEBT_OVER_K +0.05 read 65.134. */
static const float    DEBT_OVER_K         = 0.0f;    // K, in-transit allowance above setpoint
static const float    RISE_FACTOR         = 1.25f;   // safety factor on post_rise
static const uint32_t DEBT_MAX_MS         = 600000;  // debt term ends 10 min into HOLD

/* ---------------- room temperature and loss law ----------------------
 * AMB_*: drift measurement while the heater is off (idle, WATCH).
 * WFIT_*: loss-law fit from the learning run's WATCH cool-down. The first
 *   5 min are skipped (heat still spreading inside the block), then the
 *   cooling rate is measured over 150 s windows for up to 60 min. */
static const uint8_t  AMB_HIST_N          = 61;      // 2 s samples = 120 s
static const uint8_t  AMB_MIN_N           = 31;      // 60 s minimum before 'start'
static const uint32_t AMB_SAMPLE_MS       = 2000;
static const float    AMB_SLOPE_LEARN     = 0.0005f; // K/s, learning run needs less drift
static const float    AMB_ODD_K           = 0.10f;   // K, reading this far off the drift trend is reported
static const uint32_t WFIT_SKIP_MS        = 300000;
static const uint32_t WFIT_WIN_MS         = 150000;
static const uint32_t WFIT_MAX_MS         = 3600000;
static const uint8_t  WFIT_MAX_WIN        = 24;
static const float    I_BAND_K            = 0.5f;    // K, integral only acts this close

/* ROOM_*: room sensor. One reading every ROOM_PERIOD_MS. DS18B20: a 12-bit
 * conversion takes up to 750 ms, ROOM_CONV_MS leaves margin (TMP117 does
 * not need it, it converts continuously). A reading
 * older than ROOM_MAX_AGE_MS is not used (fallback: drift estimate). */
static const uint32_t ROOM_PERIOD_MS      = 5000;
static const uint32_t ROOM_CONV_MS        = 800;
static const uint32_t ROOM_MAX_AGE_MS     = 30000;
static const float    ROOM_FILT_S         = 20.0f;   // s, smoothing time constant
static const float    ROOM_MIN_C          = -20.0f;  // plausibility window
static const float    ROOM_MAX_C          = 60.0f;   // also rejects the 85 degC power-on value
static const float    ROOM_WARN_K         = 1.5f;    // learning run: block vs room warning

/* ---------------- hold trim -------------------------------------------
 * Gains in WATTS, converted to duty by dividing by p_real. A duty-based gain
 * scales with heater power: the same 0.10 duty/K is 1.95 W/K at 19.5 W but
 * 7.8 W/K at 78 W. The feedforward error the integral must cancel is
 * C_eff * (slope error), a heat flow independent of heater power, so the
 * integral authority belongs in watts too.
 * Values = old duty gains x 19.5 W (the validated 6 V tuning).
 * -------------------------------------------------------------------- */
static const float HOLD_KP_W      = 1.95f;   // W per K of error
static const float HOLD_KI_W      = 0.078f;  // W per (K*s)
static const float HOLD_I_LIMIT_W = 1.56f;   // W, symmetric clamp

/* =======================================================================
 * configuration
 *
 * p_real is the MEASURED heater power at the supply voltage in use. The
 * firmware adds its own safety factor (P_SAFETY) wherever safety depends on
 * it, and uses p_real unmodified wherever it computes a physical quantity
 * (P_loss, C_eff). Enter what you measured; do not pad it.
 *
 * k_mass and k_pwr record the plant the stored k was learned against. k is
 * a property of the hardware, not of the setpoint, so a setpoint change
 * keeps it. A change to mass_g or p_real does not: those define the safety
 * bound itself.
 * ==================================================================== */
struct Cfg {
  uint16_t version = CFG_VERSION;
  float rref       = 4293.0f;  // ohm, MEASURED reference resistor, not nominal
                               // (control board R24, ERA-3ARB432V, measured 4293;
                               // the old breakout's was 4277)
  float rnom       = 1000.0f;  // ohm, PT1000 at 0 degC
  float cal_offset = 0.0f;     // K, added to computed temperature
  float mass_g     = 96.75f;   // g, BARE block only (erring low is safe).
                               // Block #2 (2026-10); block #1 was 68.0 g
  float p_real     = 91.7f;    // W, CALCULATED cold value for cartridge pair #2:
                               // 24.0^2 / 6.28 ohm. Errs high (safe) until replaced
                               // by the measured V*I under load
  float setpoint   = 65.0f;    // degC
  float tol        = 0.2f;     // K, reported tolerance
  float margin     = 0.05f;    // fraction of each pulse held back
  float k          = 0.0f;     // s/K, 0 = not learned, use bound
  float k_mass     = 0.0f;     // g, plant fingerprint for k
  float k_pwr      = 0.0f;     // W, plant fingerprint for k
  float k_maxgrow  = 1.5f;     // cap on per-pulse growth of k
  float r_ba       = 0.0f;     // K/W, learned block-to-ambient resistance, 0 = not learned
  float post_rise  = 0.0f;     // K, learned rise of the reading after a pulse is cut
  float c_total    = 0.0f;     // J/K, total heat capacity from the learning run, 0 = unknown
  float rba_dT0    = 0.0f;     // K, (T_set - T_amb) at which r_ba was measured
  float loss_n     = 1.0f;     // loss ~ (T - T_amb)^loss_n, from the WATCH fit
  float fast_reserve = 1.0f;   // K, fast pulse aims for a peak this far below setpoint
  bool  fast_enable  = true;   // false forces the learning sequence
  uint32_t hold_s  = 1800;     // s, 0 = hold until stopped
  bool  filt50     = true;     // 50 Hz mains notch
  bool  log_csv    = false;    // csv for the serial plotter, else aligned text
} cfg;

/* ---------------- state ----------------------------------------------- */
enum State { IDLE, PULSE, SETTLE, HOLD, FAULT, WATCH, PRESTART, MANUAL };
static const char *STATE_NAME[] = {"IDLE", "PULSE", "SETTLE", "HOLD", "FAULT", "WATCH", "PRESTART", "MANUAL"};
State state = IDLE;

bool     gate_state     = false;
uint32_t gate_on_since  = 0;
uint32_t on_accum_ms    = 0;     // true energised time in the current pulse

float    t_now          = NAN;   // last valid reading, degC
uint32_t t_now_ms       = 0;
bool     sensor_ok      = false;

float    pulse_t_start   = 0.0f;
uint32_t pulse_target_ms = 0;
uint32_t pulse_check_ms  = 0;
uint8_t  pulse_count     = 0;
uint32_t pulse_log_ms    = 0;     // time of the previous logged pulse reading
uint32_t pulse_log_on_ms = 0;     // energised time at that reading

uint32_t settle_began_ms = 0;
uint32_t settle_sample_ms= 0;
float    slope_ref_t     = 0.0f;  // anchor for the windowed slope
uint32_t slope_ref_ms    = 0;
float    slope_kps       = 0.0f;  // K/s, signed, last windowed value
bool     slope_valid     = false;
float    cool_slope_kps  = 0.0f;  // K/s, magnitude, last measured cooling rate

uint32_t run_began_ms    = 0;
uint32_t hold_began_ms   = 0;
uint32_t hold_cycle_ms   = 0;
float    hold_integral   = 0.0f;  // W (see hold trim)
float    hold_duty       = 0.0f;
uint32_t hold_on_ms      = 0;
float    hold_del_sum    = 0.0f;  // delivered duty accumulated over the averaging window
uint32_t hold_del_n      = 0;
float    run_start_T     = NAN;   // block temperature at 'start', used as ambient
uint32_t run_on_ms       = 0;     // total energised time this run, all phases
uint32_t heatup_on_ms    = 0;     // run_on_ms at the moment HOLD began
uint32_t watch_ms        = 0;     // last WATCH print
float    hold_err_sum    = 0.0f;  // sum of |err| over the averaging window
uint32_t hold_sat_n      = 0;     // cycles whose on-time hit the duty ceiling
float    k_first_run     = NAN;   // k_meas from the first pulse of this run -- the
                                  // least loss-contaminated value, used for C_eff
uint32_t t_handover_ms   = 0;     // run time at which HOLD began, 0 = not yet
uint32_t t_reach_ms      = 0;     // run time of first reading within tol, 0 = not yet
float    run_T_max       = NAN;   // highest reading during PULSE/SETTLE/HOLD

bool     run_fast        = false; // this run uses the fast heat-up
bool     coast_active    = false; // SETTLE is the post-pulse coast of a fast run
bool     fast_truncated  = false; // fast pulse hit MAX_PULSE_MS before the cut
float    fast_cut_T      = NAN;   // degC, reading at which the fast pulse is cut
float    fast_prev_T     = NAN;   // previous in-pulse reading, for the rate
uint32_t fast_prev_ms    = 0;
float    settle_T_cut    = NAN;   // reading taken the moment a pulse ended
float    settle_peak     = NAN;   // highest reading since that moment
uint8_t  coast_flat_n    = 0;
float    e_loss_J        = 0.0f;  // modelled heat lost to the room since 'start', J
float    s_lin           = 0.0f;  // integral of (T - T_amb) dt since 'start', K*s
float    int_prev_T      = NAN;   // previous reading for the two integrals above
uint32_t int_prev_ms     = 0;
float    run_amb         = NAN;   // room temperature used for this run, degC
float    hold_T_sum      = 0.0f;  // sum of T over the averaging window
float    transit_x       = 0.0f;  // filtered excess duty = heat still on its way to the sensor
uint32_t t_last_out_ms   = 0;     // run time of the last HOLD reading outside tol

float    amb_T[AMB_HIST_N];       // heater-off readings for the drift estimate
uint32_t amb_ms[AMB_HIST_N];
uint8_t  amb_n = 0, amb_i = 0;
uint32_t idle_ms         = 0;     // last idle / prestart read

bool     wfit_active     = false; // learning-run WATCH is fitting the loss law
uint32_t wfit_start_ms   = 0;
uint32_t wfit_win_ms     = 0;
float    wf_n = 0, wf_st = 0, wf_sT = 0, wf_stt = 0, wf_stT = 0;
float    wfit_dT[WFIT_MAX_WIN];
float    wfit_slope[WFIT_MAX_WIN];
uint8_t  wfit_k          = 0;
float    run_post_rise   = 0.0f;  // K, largest post-cut rise seen in this run
float    hold_amb_sum    = 0.0f;  // sum of the room temperature over the averaging window

float    room_T          = NAN;   // degC, filtered room-sensor reading, NAN = never read
float    room_raw        = NAN;   // degC, last unfiltered reading
uint32_t room_ms         = 0;     // time of the last valid reading
uint32_t room_req_ms     = 0;     // time the last conversion was requested
bool     room_converting = false;
bool     room_was_valid  = false; // for printing transitions only once
bool     room_lost_warned= false; // a loss message was printed
bool     run_room_live   = false; // this run follows the room sensor
char     room_err[40]    = {0};   // last read problem, for 'status'
bool     status_fresh    = false; // 'status' took its own block reading

char     fault_msg[72]   = {0};

/* manual outputs (see 'manual outputs' below) */
bool     manual_heat     = false; // heater requested by 'heat on'
uint32_t manual_read_ms  = 0;
bool    out_pump = false, out_stat = false;
uint8_t out_red  = 0,     out_blue = 0;        // %, 0 = off
uint8_t red_last = 100,   blue_last = 100;     // brightness 'on' / toggle returns to

/* =======================================================================
 * logging
 * ==================================================================== */
/* duty_cmd is what the PI asked for; duty_del is the heater time actually
 * delivered in the cycle just ended. They differ whenever the interlock
 * refuses a commanded cycle, so only duty_del may be used to compute the
 * heat loss:   P_loss = duty_del * P_heater. */
static const char *CSV_HEADER = "t_s,T_degC,setpoint,duty_cmd,duty_del,state,T_room";

bool roomValid();

void logLine(float T, float duty_cmd, float duty_del) {
  float t_s = (millis() - run_began_ms) / 1000.0f;
  float Tr  = roomValid() ? room_T : NAN;
  /* The fast-run coast is a SETTLE internally; label it COAST in the log. */
  const char *st = (state == SETTLE && coast_active) ? "COAST" : STATE_NAME[state];
  if (cfg.log_csv) Serial.printf("%.1f,%.3f,%.2f,%.4f,%.4f,%s,%.2f\n",
                                 t_s, T, cfg.setpoint, duty_cmd, duty_del, st, Tr);
  else             Serial.printf("%8.1f s  T %8.3f degC  err %+7.3f K  cmd %6.2f %%  del %6.2f %%"
                                 "  room %6.2f\n",
                                 t_s, T, cfg.setpoint - T, duty_cmd * 100.0f, duty_del * 100.0f, Tr);
}

#if !ROOM_SENSOR_TMP117
/* =======================================================================
 * room sensor: DS18B20 on 1-Wire, bit-banged on an open-drain GPIO
 *
 * Standard-speed 1-Wire slot timing (Maxim application note 126), in us:
 *   reset     low 480, release, sample presence at +70, wait 410
 *   write 1   low 6,  release 64          write 0   low 60, release 10
 *   read      low 3,  release, sample at +10 from release, wait 53
 * Each slot runs inside a critical section so an interrupt cannot stretch
 * it; the longest one is 70 us. Only one device on the bus: SKIP ROM.
 * ==================================================================== */
static portMUX_TYPE ow_mux = portMUX_INITIALIZER_UNLOCKED;
static const gpio_num_t OW_PIN = (gpio_num_t)PIN_ROOM;

void owInit() {
  gpio_config_t c = {};
  c.pin_bit_mask = 1ULL << PIN_ROOM;
  c.mode         = GPIO_MODE_INPUT_OUTPUT_OD;   // drives low or releases, always readable
  c.pull_up_en   = GPIO_PULLUP_ENABLE;          // weak, only keeps an empty pin defined;
  c.pull_down_en = GPIO_PULLDOWN_DISABLE;       // the external 4.7 kohm does the real work
  c.intr_type    = GPIO_INTR_DISABLE;
  gpio_config(&c);
  gpio_set_level(OW_PIN, 1);
}

/* true = a device answered. A line that does not go high on release is a
 * short or a missing pull-up and counts as no device. */
bool owReset() {
  gpio_set_level(OW_PIN, 1);
  uint8_t n = 125;
  while (!gpio_get_level(OW_PIN)) { if (--n == 0) return false; delayMicroseconds(2); }
  gpio_set_level(OW_PIN, 0);
  delayMicroseconds(480);
  portENTER_CRITICAL(&ow_mux);
  gpio_set_level(OW_PIN, 1);
  delayMicroseconds(70);
  bool present = !gpio_get_level(OW_PIN);
  portEXIT_CRITICAL(&ow_mux);
  delayMicroseconds(410);
  return present;
}

void owWriteBit(uint8_t b) {
  portENTER_CRITICAL(&ow_mux);
  gpio_set_level(OW_PIN, 0);
  delayMicroseconds(b ? 6 : 60);
  gpio_set_level(OW_PIN, 1);
  portEXIT_CRITICAL(&ow_mux);
  delayMicroseconds(b ? 64 : 10);
}

uint8_t owReadBit() {
  portENTER_CRITICAL(&ow_mux);
  gpio_set_level(OW_PIN, 0);
  delayMicroseconds(3);
  gpio_set_level(OW_PIN, 1);
  delayMicroseconds(10);
  uint8_t r = gpio_get_level(OW_PIN) ? 1 : 0;
  portEXIT_CRITICAL(&ow_mux);
  delayMicroseconds(53);
  return r;
}

void owWriteByte(uint8_t v) {             // least significant bit first
  for (uint8_t i = 0; i < 8; i++) { owWriteBit(v & 1); v >>= 1; }
}

uint8_t owReadByte() {
  uint8_t v = 0;
  for (uint8_t i = 0; i < 8; i++) v |= owReadBit() << i;
  return v;
}

/* Dallas/Maxim CRC-8, polynomial x^8 + x^5 + x^4 + 1 (reflected 0x8C). */
uint8_t owCrc8(const uint8_t *d, uint8_t n) {
  uint8_t c = 0;
  while (n--) {
    uint8_t b = *d++;
    for (uint8_t i = 0; i < 8; i++) {
      uint8_t mix = (c ^ b) & 1;
      c >>= 1;
      if (mix) c ^= 0x8C;
      b >>= 1;
    }
  }
  return c;
}

#endif  // !ROOM_SENSOR_TMP117

bool roomValid() {
  return !isnan(room_T) && (millis() - room_ms) < ROOM_MAX_AGE_MS;
}

void roomFail(const char *why) {
  snprintf(room_err, sizeof(room_err), "%s", why);
}

bool roomAccept(float t, uint32_t now, bool valid);

#if !ROOM_SENSOR_TMP117
/* Starts one temperature conversion (result ready after <= 750 ms). */
bool roomConvert() {
  if (!owReset()) { roomFail("no presence pulse"); return false; }
  owWriteByte(0xCC);          // SKIP ROM
  owWriteByte(0x44);          // CONVERT T
  return true;
}

/* Reads the result of the last conversion, checks it and updates room_T. */
bool roomFetch() {
  uint32_t now = millis();
  bool valid = roomValid();
  uint8_t sp[9];
  if (!owReset()) { roomFail("no presence pulse"); return false; }
  owWriteByte(0xCC);
  owWriteByte(0xBE);          // READ SCRATCHPAD
  for (uint8_t i = 0; i < 9; i++) sp[i] = owReadByte();
  /* CRC over bytes 0..7, plus the fixed bits of the config register
     (bit 7 = 0, bits 4..0 = 1): an all-zero bus (short) passes the CRC
     but not this. */
  if (owCrc8(sp, 8) != sp[8] || (sp[4] & 0x9F) != 0x1F) { roomFail("CRC error"); return false; }
  int16_t raw = (int16_t)((uint16_t)sp[0] | ((uint16_t)sp[1] << 8));
  return roomAccept(raw * 0.0625f, now, valid);
}
#endif  // !ROOM_SENSOR_TMP117

/* Checks one reading and feeds it into the filtered room value. */
bool roomAccept(float t, uint32_t now, bool valid) {
  if (t < ROOM_MIN_C || t > ROOM_MAX_C) { roomFail("implausible value"); return false; }

  float dt = (now - room_ms) / 1000.0f;
  if (isnan(room_T) || !valid) room_T = t;                  // first or after a gap
  else                         room_T += (t - room_T) * (dt / (ROOM_FILT_S + dt));
  room_raw  = t;
  room_ms   = now;
  room_err[0] = 0;

  /* During a run the room value follows the sensor. */
  if (run_room_live && (state == PULSE || state == SETTLE || state == HOLD || state == WATCH))
    run_amb = room_T;
  return true;
}

#if ROOM_SENSOR_TMP117
/* =======================================================================
 * room sensor: TMP117 on I2C
 *
 * Registers (TI datasheet SNOSD82): 0x00 temperature, signed 16 bit,
 * 1 LSB = 7.8125 mK; 0x01 configuration; 0x0F device ID (bits 11..0 =
 * 0x117). Configuration written at boot: 0x0220 = continuous conversion,
 * CONV 100 (1 s cycle), AVG 01 (8 averages, ~125 ms active per second), so
 * the chip warms itself by far less than its 0.1 K accuracy. Until its first
 * conversion the result register holds 0x8000 (-256 degC), which the
 * plausibility window rejects.
 * ==================================================================== */
static const uint8_t  TMP117_REG_TEMP = 0x00;
static const uint8_t  TMP117_REG_CFG  = 0x01;
static const uint8_t  TMP117_REG_ID   = 0x0F;
static const uint16_t TMP117_CFG      = 0x0220;
static const uint32_t I2C_HZ          = 100000;   // 100 kHz: tolerant of a cable of up to ~1 m
bool tmp117_ok = false;                           // ID matched at boot

/* Register pointer write + 2-byte read, MSB first. false on any bus error. */
bool tmpRead16(uint8_t reg, uint16_t &v) {
  Wire.beginTransmission(TMP117_ADDR);
  Wire.write(reg);
  if (Wire.endTransmission(false) != 0) return false;           // no ACK
  if (Wire.requestFrom((uint8_t)TMP117_ADDR, (uint8_t)2) != 2) return false;
  uint8_t hi = Wire.read(), lo = Wire.read();
  v = (uint16_t)hi << 8 | lo;
  return true;
}

bool tmpWrite16(uint8_t reg, uint16_t v) {
  Wire.beginTransmission(TMP117_ADDR);
  Wire.write(reg);
  Wire.write((uint8_t)(v >> 8));
  Wire.write((uint8_t)(v & 0xFF));
  return Wire.endTransmission() == 0;
}

bool roomFetch() {
  uint32_t now = millis();
  bool valid = roomValid();
  if (!tmp117_ok) { roomFail("TMP117 not found at boot"); return false; }
  uint16_t raw;
  if (!tmpRead16(TMP117_REG_TEMP, raw)) { roomFail("I2C: no answer"); return false; }
  return roomAccept((int16_t)raw * 0.0078125f, now, valid);
}

/* Boot: checks the ID, sets the configuration and waits for the first
 * result (blocking up to ~1.1 s, heater off). */
void roomInit() {
  Wire.begin(PIN_SDA, PIN_SCL, I2C_HZ);
  Wire.setTimeOut(20);                       // ms: a stuck bus cannot hang the loop
  uint16_t id = 0;
  if (!tmpRead16(TMP117_REG_ID, id)) {
    roomFail("no ACK at 0x48 -- check wiring/ADD0");
    return;
  }
  if ((id & 0x0FFF) != 0x0117) {
    char b[40]; snprintf(b, sizeof(b), "wrong device ID 0x%04X", id); roomFail(b);
    return;
  }
  tmp117_ok = true;
  tmpWrite16(TMP117_REG_CFG, TMP117_CFG);   // a failed write leaves the identical default
  uint32_t t0 = millis();
  while (millis() - t0 < 1100) {             // first conversion: ~125 ms
    delay(50);
    if (roomFetch()) break;
  }
  room_req_ms    = millis();
  room_was_valid = roomValid();
}

/* Called every loop pass. One short read every ROOM_PERIOD_MS. Nothing is
 * done while a HOLD cycle has the heater on, so hold on-times stay exact. */
void roomService() {
  uint32_t now = millis();
  bool valid = roomValid();
  if (valid != room_was_valid) {
    if (!valid)
      Serial.printf("[ROOM] no valid room reading for %u s (%s) -- drift estimate used%s\n",
                    (unsigned)(ROOM_MAX_AGE_MS / 1000), room_err[0] ? room_err : "no sensor",
                    run_room_live ? "; this run keeps the last value" : "");
    else if (room_lost_warned)
      Serial.println("[ROOM] room sensor reading valid again");
    room_lost_warned = !valid;
    room_was_valid   = valid;
  }
  if (gate_state && state == HOLD) return;
  if (now - room_req_ms < ROOM_PERIOD_MS) return;
  room_req_ms = now;
  roomFetch();
}
#else
/* Boot: forces 12-bit resolution (0.0625 K) in the scratchpad (not copied
 * to the sensor's EEPROM) and takes the first reading, blocking ~0.8 s with
 * the heater off, so the boot status already shows the room temperature. */
void roomInit() {
  owInit();
  if (!owReset()) { roomFail("no presence pulse"); return; }
  owWriteByte(0xCC);          // SKIP ROM
  owWriteByte(0x4E);          // WRITE SCRATCHPAD: TH, TL, config
  owWriteByte(0x4B);
  owWriteByte(0x46);
  owWriteByte(0x7F);          // 12 bit
  if (!roomConvert()) return;
  delay(ROOM_CONV_MS);
  roomFetch();
  room_req_ms    = millis();
  room_was_valid = roomValid();
}

/* Called every loop pass. Two short bus transactions per reading: start a
 * conversion, then 0.8 s later read the 9-byte scratchpad. Nothing is done
 * while a HOLD cycle has the heater on, so hold on-times stay exact. */
/* Only a LOST sensor is announced (the room value is in 'status' and in
 * every log line); recovery is announced only after a loss message. */
void roomService() {
  uint32_t now = millis();
  bool valid = roomValid();
  if (valid != room_was_valid) {
    if (!valid)
      Serial.printf("[ROOM] no valid room reading for %u s (%s) -- drift estimate used%s\n",
                    (unsigned)(ROOM_MAX_AGE_MS / 1000), room_err[0] ? room_err : "no sensor",
                    run_room_live ? "; this run keeps the last value" : "");
    else if (room_lost_warned)
      Serial.println("[ROOM] room sensor reading valid again");
    room_lost_warned = !valid;
    room_was_valid   = valid;
  }
  if (gate_state && state == HOLD) return;

  if (!room_converting) {
    if (now - room_req_ms < ROOM_PERIOD_MS) return;
    room_req_ms = now;
    room_converting = roomConvert();
    return;
  }
  if (now - room_req_ms < ROOM_CONV_MS) return;
  room_converting = false;
  roomFetch();
}
#endif  // ROOM_SENSOR_TMP117

/* =======================================================================
 * pressure sensor U6: XGZP6847D, two chip generations (CFSensor)
 *
 * The same part number exists with two different chips inside. The firmware
 * finds out which one is fitted at boot (and again on 'monitor' / 'i2cscan'):
 *
 * OLD ("non-C", datasheet v3.0 or earlier), I2C 0x6D:
 *   write 0x0A to 0x30 (combined conversion), wait until bit 3 of 0x30 is 0,
 *   read 0x06..0x08 = pressure (24 bit signed), 0x09..0x0A = temperature.
 *     p [Pa]   = raw_p / K                 (K from the range, see below)
 *     T [degC] = raw_t / 256
 *
 * NEW ("C series", datasheet after v3.0), I2C 0x58:   <- fitted on this board
 *   0x00 ID (reads 0x58), 0x20/0x21 temperature calibration (read once).
 *   write 0x01 to 0x01 (start one measurement), wait 20 ms,
 *   read 0x04..0x06 = pressure (24 bit signed), 0x07..0x08 = temperature.
 *     p [Pa]   = raw_p / 2^21 * span       span = PMAX - PMIN of the range, Pa
 *     T [degC] = (raw_t - offset) / 2^shift + 25
 *                offset = +-2^(reg20 & 0x7F), sign = bit 7 of reg20
 *                shift  = reg21 / 10 (integer division)
 *
 * Range of the fitted sensor: -100..0 kPa (vacuum)
 *   -> span 100000 Pa (new chip), K 64 (old chip). Vacuum reads negative.
 * Other ranges: 'set press_span <Pa>' (new chip) or 'set press_k <K>' (old
 * chip), stored in NVS at once, separate from the profiles.
 *   K table, old chip (K follows the size of the range):
 *     500 < P <= 1000 kPa  8      260 < P <= 500  16     131 < P <= 260  32
 *      65 < P <=  131     64       32 < P <=  65 128      16 < P <=  32 256
 *       8 < P <=   16    512        4 < P <=   8 1024      2 <= P <=  4 2048
 *       1 <= P <   2    4096             P <   1 8192
 * Read only on request ('monitor'), never by the controller.
 * ==================================================================== */
#define XGZ_ADDR_C  0x58         // new chip
static const float PRESS_K_DEFAULT    = 64.0f;      // old chip, -100..0 kPa
static const float PRESS_SPAN_DEFAULT = 100000.0f;  // new chip, Pa, -100..0 kPa
float   press_k    = PRESS_K_DEFAULT;
float   press_span = PRESS_SPAN_DEFAULT;
uint8_t xgz_addr   = 0;          // 0 = not found, XGZ_ADDR (old) or XGZ_ADDR_C (new)
bool    xgz_ok     = false;      // found at boot
float   xgz_t_off  = 0.0f;       // new chip: temperature offset, counts
int     xgz_t_shift = 0;         // new chip: temperature shift

bool xgzRead8(uint8_t addr, uint8_t reg, uint8_t &v) {
  Wire.beginTransmission(addr);
  Wire.write(reg);
  if (Wire.endTransmission(false) != 0) return false;
  if (Wire.requestFrom(addr, (uint8_t)1) != 1) return false;
  v = Wire.read();
  return true;
}

bool xgzWrite8(uint8_t addr, uint8_t reg, uint8_t v) {
  Wire.beginTransmission(addr);
  Wire.write(reg);
  Wire.write(v);
  return Wire.endTransmission() == 0;
}

bool i2cPresent(uint8_t addr) {
  Wire.beginTransmission(addr);
  return Wire.endTransmission() == 0;
}

/* Finds the sensor and, for the new chip, reads its temperature calibration. */
bool xgzDetect() {
  xgz_addr = 0;
  if (i2cPresent(XGZ_ADDR)) { xgz_addr = XGZ_ADDR; return true; }
  if (!i2cPresent(XGZ_ADDR_C)) return false;
  uint8_t id = 0, c20 = 0, c21 = 0;
  if (!xgzRead8(XGZ_ADDR_C, 0x00, id) || !xgzRead8(XGZ_ADDR_C, 0x20, c20) ||
      !xgzRead8(XGZ_ADDR_C, 0x21, c21)) return false;
  if (id != XGZ_ADDR_C)
    Serial.printf("[PRESS] note: ID register reads 0x%02X (expected 0x58)\n", id);
  float off = ldexpf(1.0f, c20 & 0x7F);
  xgz_t_off   = (c20 & 0x80) ? -off : off;
  xgz_t_shift = c21 / 10;
  xgz_addr    = XGZ_ADDR_C;
  return true;
}

/* One measurement. raw_p = signed 24-bit pressure count, p_pa and t_c
 * converted. false + reason on any bus error or timeout. */
bool pressRead(int32_t &raw_p, float &p_pa, float &t_c, const char *&err) {
  if (xgz_addr == 0 && !xgzDetect()) { err = "no answer at 0x6D or 0x58"; return false; }
  uint8_t b[5];
  if (xgz_addr == XGZ_ADDR_C) {
    if (!xgzWrite8(xgz_addr, 0x01, 0x01)) { xgz_addr = 0; err = "no answer at 0x58"; return false; }
    delay(25);                                          // datasheet example: 20 ms
    for (uint8_t i = 0; i < 5; i++)                     // single-register reads only
      if (!xgzRead8(xgz_addr, 0x04 + i, b[i])) { err = "read error (data)"; return false; }
  } else {
    if (!xgzWrite8(xgz_addr, 0x30, 0x0A)) { xgz_addr = 0; err = "no answer at 0x6D"; return false; }
    uint32_t t0 = millis();
    uint8_t  cmd = 0x08;
    do {
      delay(5);
      if (!xgzRead8(xgz_addr, 0x30, cmd)) { err = "read error (status)"; return false; }
    } while ((cmd & 0x08) && millis() - t0 < 100);
    if (cmd & 0x08) { err = "conversion did not finish within 100 ms"; return false; }
    for (uint8_t i = 0; i < 5; i++)
      if (!xgzRead8(xgz_addr, 0x06 + i, b[i])) { err = "read error (data)"; return false; }
  }
  int32_t p = ((int32_t)b[0] << 16) | ((int32_t)b[1] << 8) | b[2];
  if (p & 0x800000) p -= 0x1000000;                     // 24-bit two's complement
  int16_t t = (int16_t)(((uint16_t)b[3] << 8) | b[4]);
  raw_p = p;
  if (xgz_addr == XGZ_ADDR_C) {
    p_pa = p / 2097152.0f * press_span;                 // 2^21 = 2097152
    t_c  = ldexpf((float)t - xgz_t_off, -xgz_t_shift) + 25.0f;
  } else {
    p_pa = press_k > 0.0f ? p / press_k : NAN;
    t_c  = t / 256.0f;
  }
  return true;
}

void pressSaveSettings() {
  prefs.begin("blockheat", false);
  prefs.putFloat("press_k", press_k);
  prefs.putFloat("press_span", press_span);
  prefs.end();
}

const char *xgzName() {
  return xgz_addr == XGZ_ADDR_C ? "new chip (C series) at 0x58"
       : xgz_addr == XGZ_ADDR   ? "old chip at 0x6D" : "not found";
}

void pressInit() {
#if !ROOM_SENSOR_TMP117
  Wire.begin(PIN_SDA, PIN_SCL, 100000);     // with the TMP117, roomInit() already did this
  Wire.setTimeOut(20);
#endif
  prefs.begin("blockheat", true);
  press_k    = prefs.isKey("press_k")    ? prefs.getFloat("press_k", PRESS_K_DEFAULT)       : PRESS_K_DEFAULT;
  press_span = prefs.isKey("press_span") ? prefs.getFloat("press_span", PRESS_SPAN_DEFAULT) : PRESS_SPAN_DEFAULT;
  prefs.end();
  xgz_ok = xgzDetect();
  if (!xgz_ok) Serial.println("[PRESS] XGZP6847D: no answer at 0x6D or 0x58 -- 'i2cscan' to check the bus");
}

/* 'i2cscan': checks the idle level of both bus lines (board pull-ups
 * R27/R28 only, ESP pull-ups off) and lists every address that answers. */
void i2cScan() {
  Wire.end();
  pinMode(PIN_SDA, INPUT);
  pinMode(PIN_SCL, INPUT);
  delay(2);
  int sda = digitalRead(PIN_SDA), scl = digitalRead(PIN_SCL);
  Serial.printf("[I2C] idle level  SDA (IO%d) %s   SCL (IO%d) %s\n",
                PIN_SDA, sda ? "high, ok" : "LOW -- shorted, held low, or pull-up R27 missing",
                PIN_SCL, scl ? "high, ok" : "LOW -- shorted, held low, or pull-up R28 missing");
  Wire.begin(PIN_SDA, PIN_SCL, 100000);
  Wire.setTimeOut(20);
  uint8_t n = 0;
  for (uint8_t a = 1; a < 127; a++) {
    Wire.beginTransmission(a);
    if (Wire.endTransmission() != 0) continue;
    n++;
    const char *who = (a == XGZ_ADDR)   ? "XGZP6847D pressure sensor U6 (old chip)"
                    : (a == XGZ_ADDR_C) ? "XGZP6847D pressure sensor U6 (new chip, C series)"
                    : (a >= 0x48 && a <= 0x4B) ? "TMP117 (J11)" : "unknown device";
    Serial.printf("[I2C] 0x%02X  %s\n", a, who);
  }
  if (n == 0) Serial.println("[I2C] no device answered");
  if (xgzDetect()) xgz_ok = true;
}

/* Printed by 'monitor'. Tries the sensor even if it was missing at boot. */
void pressPrint() {
  int32_t raw; float p, t; const char *err = "";
  if (!pressRead(raw, p, t, err)) { Serial.printf("P = --   (XGZP6847D: %s)\n", err); return; }
  if (isnan(p))
    Serial.printf("P raw = %ld counts  (K not set: 'set press_k <K>')   sensor T = %.2f degC\n",
                  (long)raw, t);
  else
    Serial.printf("P = %.3f kPa  (%.1f Pa, raw %ld)   sensor T = %.2f degC\n",
                  p / 1000.0f, p, (long)raw, t);
}


/* =======================================================================
 * gate control -- every write to the heater goes through these two
 * ==================================================================== */
void gateOn() {
  if (gate_state) return;
  if (!sensor_ok) return;                                  // no reading, no heat
  if (t_now >= cfg.setpoint - INTERLOCK_MARGIN) return;    // hard interlock
  gate_state    = true;
  gate_on_since = millis();
  digitalWrite(PIN_HEATER, HIGH);
}

void gateOff() {
  if (gate_state) {
    uint32_t span = millis() - gate_on_since;
    on_accum_ms += span;      // per-pulse / per-hold-cycle
    run_on_ms   += span;      // whole run, never reset mid-run
    gate_state = false;
  }
  digitalWrite(PIN_HEATER, LOW);
}

void toFault(const char *msg) {
  gateOff();
  manual_heat = false;
  snprintf(fault_msg, sizeof(fault_msg), "%s", msg);
  state = FAULT;
  Serial.printf("[FAULT] %s -- heater latched off, 'clearfault' to reset\n", fault_msg);
}

/* =======================================================================
 * sensor
 *   Blanks the gate, waits out the electrical settling, takes a one-shot
 *   conversion, then restores the gate if it was on. On-time accounting
 *   stays exact because gateOn/gateOff bracket every energised interval.
 * ==================================================================== */
void ambPush(float T);
void ambReport(uint8_t newest);
void runIntegrate(float T);

/* One MAX31865 conversion -> degC (cal_offset applied). false on a fault,
 * a rail value or an impossible temperature; the reason is printed. */
bool rtdConvert(float *out) {
  delay(READ_DELAY_MS);

  uint16_t raw = sensor.readRTD();     // blocks ~75 ms with the 50 Hz filter
  uint8_t  f   = sensor.readFault();

  if (f) {
    sensor.clearFault();
    Serial.printf("[RTD] fault 0x%02X\n", f);
    return false;
  }
  if (raw == 0 || raw == 0x7FFF) {
    Serial.println("[RTD] rail reading -- check CS, Rref, 2-wire config");
    return false;
  }

  float R = ((float)raw / 32768.0f) * cfg.rref;

  /* Callendar-Van Dusen inverse, valid above 0 degC */
  float Z1 = -CVD_A;
  float Z2 = CVD_A * CVD_A - 4.0f * CVD_B;
  float Z3 = 4.0f * CVD_B / cfg.rnom;
  float Z4 = 2.0f * CVD_B;
  float T  = (sqrtf(Z2 + Z3 * R) + Z1) / Z4 + cfg.cal_offset;

  if (isnan(T) || T < -50.0f || T > 400.0f) {
    Serial.println("[RTD] implausible value");
    return false;
  }
  *out = T;
  return true;
}

/* Glitch filter (2026-11). The block cannot change faster than about
 * 1 K/s (full heater power), so a reading that jumps more than
 * RTD_JUMP_K + rate * (time since the last reading) is converted
 * again at once. The re-read decides: back near the last value -> the first
 * was a glitch and is dropped; close to the first -> the step is real and
 * kept; neither -> a third reading (back to normal: used, else the median).
 * Each case is printed. */
static const float RTD_JUMP_K      = 0.5f;  // K, allowed jump on top of the rate
static const float RTD_RATE_HEAT   = 1.5f;  // K/s, PULSE: above the fastest real heating (~1 K/s)
static const float RTD_RATE_QUIET  = 0.3f;  // K/s, all other states (heater off or hold duty)
static const float RTD_AGREE_K  = 0.5f;    // K, two readings this close agree
uint32_t rtd_glitch_n = 0, rtd_glitch_ms = 0;
float    rtd_glitch_dK = 0.0f;

bool readBlock(float *out) {
  bool was_on = gate_state;
  if (was_on) gateOff();

  float T;
  if (!rtdConvert(&T)) { sensor_ok = false; return false; }

  uint32_t age = millis() - t_now_ms;
  if (!isnan(t_now) && age <= 5000) {
    float rate = (state == PULSE) ? RTD_RATE_HEAT : RTD_RATE_QUIET;
    float lim  = RTD_JUMP_K + rate * age / 1000.0f;   // a false alarm only costs one re-read
    if (fabsf(T - t_now) > lim) {
      float T2;
      if (!rtdConvert(&T2)) { sensor_ok = false; return false; }
      if (fabsf(T2 - t_now) <= lim) {
        rtd_glitch_n++; rtd_glitch_ms = millis(); rtd_glitch_dK = T - t_now;
        Serial.printf("[RTD] glitch rejected: %.3f degC (%+.2f K), re-read %.3f degC  [%lu since boot]\n",
                      T, T - t_now, T2, (unsigned long)rtd_glitch_n);
        T = T2;
      } else if (fabsf(T2 - T) <= RTD_AGREE_K) {
        Serial.printf("[RTD] step %+.2f K in %.1f s confirmed by re-read (%.3f / %.3f degC)\n",
                      T2 - t_now, age / 1000.0f, T, T2);
        T = T2;
      } else {
        float T3;                                   // third reading, take the median
        if (!rtdConvert(&T3)) { sensor_ok = false; return false; }
        float m = (fabsf(T3 - t_now) <= lim) ? T3                       // back to normal
                : fmaxf(fminf(T, T2), fminf(fmaxf(T, T2), T3));         // else the median
        rtd_glitch_n++; rtd_glitch_ms = millis(); rtd_glitch_dK = T - t_now;
        Serial.printf("[RTD] readings disagree: last %.3f, then %.3f / %.3f / %.3f degC -- %.3f used\n",
                      t_now, T, T2, T3, m);
        T = m;
      }
    }
  }

  t_now     = T;
  t_now_ms  = millis();
  sensor_ok = true;
  if ((state == PULSE || state == SETTLE || state == HOLD) &&
      (isnan(run_T_max) || T > run_T_max)) run_T_max = T;
  if (state == PULSE || state == SETTLE || state == HOLD) runIntegrate(T);
  if (state == IDLE || state == WATCH || state == PRESTART) ambPush(T);
  *out      = T;

  if (T >= ABORT_TEMP_C) { toFault("over-temperature abort"); return true; }
  if (was_on && state == PULSE) gateOn();   // gateOn re-checks the interlock
  return true;
}

/* =======================================================================
 * derived quantities
 * ==================================================================== */
float pAssumed() { return cfg.p_real * P_SAFETY; }   // W, used only for the bound

/* Gap at which the pulse loop must stop, from the cooling rate it measured
 * during the last settle. Before any settle has run, cool_slope is 0 and
 * this returns the floor. */
float handoverGap() {
  float g = cool_slope_kps * (SETTLE_MIN_MS / 1000.0f) * 2.0f;   // K
  if (g < HANDOVER_GAP_MIN) g = HANDOVER_GAP_MIN;
  if (g > HANDOVER_GAP_MAX) g = HANDOVER_GAP_MAX;
  return g;
}

float kBound() {
  /* k_min = (m * c_p) / (P_real * P_SAFETY)   [s/K]
     m in kg, c_p in J/(kg*K), P in W. Bare block, inflated power: both make
     the bound smaller than the truth, so the first pulse undershoots. */
  return (cfg.mass_g / 1000.0f) * CP_AL / pAssumed();
}

bool kIsLearned() {
  return cfg.k > 0.0f && cfg.k_mass == cfg.mass_g && cfg.k_pwr == cfg.p_real;
}

float kActive() { return kIsLearned() ? cfg.k : kBound(); }

/* k for the HOLD feedforward. duty = P_loss/P_real = |dT/dt| * C_eff/P_real,
 * so this needs k_true, NOT the drifted control k. k drifts upward through a
 * run because heat lost during a pulse inflates the measurement -- by 36 % at
 * 95 degC. Using the drifted value there commanded 90 % feedforward where
 * 47 % was correct, saturating the output. The first pulse of the run is the
 * least contaminated estimate available. */
float kForLoss() {
  return isnan(k_first_run) ? kActive() : k_first_run;
}

/* The fast model (r_ba, post_rise) belongs to the same plant as k and is
 * discarded with it. */
void kInvalidate(const char *why) {
  bool had = cfg.k != 0.0f || cfg.r_ba != 0.0f || cfg.post_rise != 0.0f;
  cfg.k = cfg.k_mass = cfg.k_pwr = 0.0f;
  cfg.r_ba = cfg.post_rise = 0.0f;
  cfg.c_total = cfg.rba_dT0 = 0.0f;
  cfg.loss_n  = 1.0f;
  model_src   = "none";
  if (had) Serial.printf("[K] learned model discarded (%s) -- next run relearns from the bound\n", why);
}

bool fastReady() { return kIsLearned() && cfg.r_ba > 0.0f && cfg.post_rise > 0.0f; }

/* ---------------- heat-loss law --------------------------------------
 * Loss to the room grows a little faster than (T - T_amb) because natural
 * convection strengthens with temperature difference. Measured on block #2:
 * R_ba 14.2 K/W at 45 K above room, 17.3 K/W at 12 K above room.
 *     R_ba(dT) = r_ba * (dT / rba_dT0)^(1 - loss_n)
 *     P_loss   = dT / R_ba(dT)                                       [W]
 * loss_n = 1 means a constant R_ba. */
float rbaAt(float dT) {
  if (cfg.r_ba <= 0.0f) return 0.0f;
  if (cfg.rba_dT0 <= 0.0f || cfg.loss_n == 1.0f) return cfg.r_ba;
  if (dT < 2.0f) dT = 2.0f;
  return cfg.r_ba * powf(dT / cfg.rba_dT0, 1.0f - cfg.loss_n);
}

/* Heat lost to the room at block temperature T, W. Uses this run's room
 * temperature estimate. Zero when no loss model is known. */
float lossW(float T) {
  if (cfg.r_ba <= 0.0f || isnan(run_amb)) return 0.0f;
  float dT = T - run_amb;
  if (dT <= 0.0f) return dT / cfg.r_ba;
  return dT / rbaAt(dT);
}

/* Integrals over the run, updated at every controller reading:
 *   s_lin    = integral of (T - T_amb) dt       -> learning run energy balance
 *   e_loss_J = integral of P_loss(T) dt         -> fast run energy debt */
void runIntegrate(float T) {
  uint32_t now = millis();
  if (!isnan(int_prev_T) && !isnan(run_amb)) {
    float dt = (now - int_prev_ms) / 1000.0f;
    s_lin    += 0.5f * ((T - run_amb) + (int_prev_T - run_amb)) * dt;
    e_loss_J += 0.5f * (lossW(T) + lossW(int_prev_T)) * dt;
  }
  int_prev_T  = T;
  int_prev_ms = now;
}

/* Heat capacity used for the energy debt: the measured total if the
 * learning run produced one, else the value k implies (smaller, see notes). */
float cDebt() { return cfg.c_total > 0.0f ? cfg.c_total : kActive() * cfg.p_real; }

/* Energy still owed to the block, J. Positive while the slow parts lag.
 *   debt = C * (T_set - T_start) + E_loss - E_delivered */
float debtJ() {
  float e_need = cDebt() * (cfg.setpoint - run_start_T);
  float e_del  = (run_on_ms / 1000.0f) * cfg.p_real;
  return e_need + e_loss_J - e_del;
}

/* Hold feedforward.
 *   FAST run:  duty_ff = P_loss(T_set) / P_real, with this run's room
 *              temperature and the learned loss law.
 *   LEARNING:  duty_ff = |dT/dt| * k   (unchanged, keeps runs comparable) */
float holdFF() {
  if (run_fast && cfg.r_ba > 0.0f) {
    float ff = lossW(cfg.setpoint) / cfg.p_real;
    return ff < 0.0f ? 0.0f : ff;
  }
  return cool_slope_kps * kForLoss();
}

/* ---------------- room temperature from heater-off drift ------------- */
void ambReset() { amb_n = 0; amb_i = 0; }

void ambPush(float T) {
  amb_T[amb_i]  = T;
  amb_ms[amb_i] = millis();
  amb_i = (amb_i + 1) % AMB_HIST_N;
  if (amb_n < AMB_HIST_N) amb_n++;
}

/* Ordinary least-squares drift of the stored heater-off readings, K/s.
 * Kept for the diagnostic print only: one bad reading at the end of the
 * window moves it by ~0.05 K/min per kelvin of error. */
float ambSlopeLS() {
  if (amb_n < 2) return 0.0f;
  double st = 0, sT = 0, stt = 0, stT = 0;
  uint32_t t0 = amb_ms[(amb_i + AMB_HIST_N - amb_n) % AMB_HIST_N];
  for (uint8_t j = 0; j < amb_n; j++) {
    uint8_t q = (amb_i + AMB_HIST_N - amb_n + j) % AMB_HIST_N;
    double t = (amb_ms[q] - t0) / 1000.0, T = amb_T[q];
    st += t; sT += T; stt += t * t; stT += t * T;
  }
  double den = amb_n * stt - st * st;
  return den > 0 ? (float)((amb_n * stT - st * sT) / den) : 0.0f;
}

/* Robust drift (Theil-Sen): the median of the slopes between all pairs of
 * readings at least AMB_PAIR_MIN_S apart, K/s. Up to about a quarter of the
 * readings can be wrong without moving it; a real warming or cooling still
 * shows, because then most pairs agree. */
static const float AMB_PAIR_MIN_S = 20.0f;
static float amb_pairs[AMB_HIST_N * (AMB_HIST_N - 1) / 2];

float ambSlope() {
  if (amb_n < 2) return 0.0f;
  uint16_t m = 0;
  for (uint8_t a = 0; a < amb_n; a++) {
    uint8_t qa = (amb_i + AMB_HIST_N - amb_n + a) % AMB_HIST_N;
    for (uint8_t b = a + 1; b < amb_n; b++) {
      uint8_t qb = (amb_i + AMB_HIST_N - amb_n + b) % AMB_HIST_N;
      float dt = (amb_ms[qb] - amb_ms[qa]) / 1000.0f;
      if (dt < AMB_PAIR_MIN_S) continue;
      amb_pairs[m++] = (amb_T[qb] - amb_T[qa]) / dt;
    }
  }
  if (m == 0) return ambSlopeLS();
  std::nth_element(amb_pairs, amb_pairs + m / 2, amb_pairs + m);
  float med = amb_pairs[m / 2];
  if (m % 2 == 0) {
    float lo = *std::max_element(amb_pairs, amb_pairs + m / 2);
    med = 0.5f * (med + lo);
  }
  return med;
}

/* Prints the drift history: both slopes, the newest readings and the
 * readings that sit far off the robust trend. Used by 'drift' and when a
 * learning start is refused. */
void ambReport(uint8_t newest) {
  if (amb_n < 2) { Serial.println("[DRIFT] no heater-off history yet"); return; }
  float s = ambSlope(), sl = ambSlopeLS();
  /* robust line through the median point */
  static float tmp[AMB_HIST_N];
  uint32_t tN = amb_ms[(amb_i + AMB_HIST_N - 1) % AMB_HIST_N];
  for (uint8_t j = 0; j < amb_n; j++) {
    uint8_t q = (amb_i + AMB_HIST_N - amb_n + j) % AMB_HIST_N;
    tmp[j] = amb_T[q] - s * ((int32_t)(amb_ms[q] - tN) / 1000.0f);
  }
  std::nth_element(tmp, tmp + amb_n / 2, tmp + amb_n);
  float c = tmp[amb_n / 2];                       // line value at the newest reading
  Serial.printf("[DRIFT] robust %+.4f K/min, least squares %+.4f K/min, %u readings over %u s\n",
                s * 60.0f, sl * 60.0f, amb_n,
                (unsigned)((tN - amb_ms[(amb_i + AMB_HIST_N - amb_n) % AMB_HIST_N]) / 1000));
  uint8_t odd = 0; float worst = 0.0f; int worst_age = 0;
  for (uint8_t j = 0; j < amb_n; j++) {
    uint8_t q = (amb_i + AMB_HIST_N - amb_n + j) % AMB_HIST_N;
    float age = (tN - amb_ms[q]) / 1000.0f;
    float r = amb_T[q] - (c - s * age);
    if (fabsf(r) > AMB_ODD_K) { odd++; if (fabsf(r) > fabsf(worst)) { worst = r; worst_age = (int)age; } }
  }
  if (odd) Serial.printf("[DRIFT] %u reading(s) off the trend by more than %.2f K, largest %+.3f K, %d s ago\n",
                         odd, AMB_ODD_K, worst, worst_age);
  else     Serial.printf("[DRIFT] all readings within %.2f K of the trend\n", AMB_ODD_K);
  if (newest > amb_n) newest = amb_n;
  Serial.print("[DRIFT] newest first:");
  for (uint8_t j = 0; j < newest; j++) {
    uint8_t q = (amb_i + AMB_HIST_N - 1 - j) % AMB_HIST_N;
    Serial.printf(" %.3f@-%us", amb_T[q], (unsigned)((tN - amb_ms[q]) / 1000));
  }
  Serial.println();
}

/* Room temperature from the block's own drift with the heater off:
 *     dT/dt = (T_amb - T) / tau,  tau = c_total * R_ba(T - T_amb)
 *  -> T_amb = T + tau * dT/dt   (solved iteratively, tau depends on T_amb)
 * Without a learned model the reading itself is the only estimate. */
float ambEstimate(float T, float slope) {
  if (cfg.c_total <= 0.0f || cfg.r_ba <= 0.0f) return T;
  float Ta = T;
  for (uint8_t it = 0; it < 6; it++) {
    float tau = cfg.c_total * rbaAt(fabsf(T - Ta));
    Ta = T + tau * slope;
  }
  if (Ta > T + 30.0f) Ta = T + 30.0f;
  if (Ta < T - 30.0f) Ta = T - 30.0f;
  return Ta;
}

void kStore(float v) {
  cfg.k      = v;
  cfg.k_mass = cfg.mass_g;
  cfg.k_pwr  = cfg.p_real;
}

/* ---------------- calibration profiles -------------------------------- */
uint8_t     prof_idx = 0;                 // index into PROFILE_DEFS
const char *prof_src = "compiled default";

void profileKey(uint8_t idx, char *key) { snprintf(key, 12, "prof%u", (unsigned)PROFILE_DEFS[idx].id); }

int profileFind(int id) {
  for (uint8_t i = 0; i < PROFILE_N; i++) if (PROFILE_DEFS[i].id == id) return i;
  return -1;
}

void profileFromDef(uint8_t idx, ProfileData &d) {
  const ProfileDef &f = PROFILE_DEFS[idx];
  d.version = PROF_VERSION;
  d.rref = f.rref; d.cal_offset = f.cal_offset; d.mass_g = f.mass_g; d.p_real = f.p_real;
  d.k = f.k; d.r_ba = f.r_ba; d.post_rise = f.post_rise;
  d.c_total = f.c_total; d.rba_dT0 = f.rba_dT0; d.loss_n = f.loss_n;
}

/* Captures cfg. k is only taken while it belongs to cfg's mass and power. */
void profileFromCfg(ProfileData &d) {
  d.version = PROF_VERSION;
  d.rref = cfg.rref; d.cal_offset = cfg.cal_offset; d.mass_g = cfg.mass_g; d.p_real = cfg.p_real;
  d.k = kIsLearned() ? cfg.k : 0.0f;
  d.r_ba = cfg.r_ba; d.post_rise = cfg.post_rise;
  d.c_total = cfg.c_total; d.rba_dT0 = cfg.rba_dT0; d.loss_n = cfg.loss_n;
}

void profileToCfg(const ProfileData &d) {
  cfg.rref = d.rref; cfg.cal_offset = d.cal_offset; cfg.mass_g = d.mass_g; cfg.p_real = d.p_real;
  if (d.k > 0.0f) kStore(d.k);            // fingerprint = this profile's mass and power
  else            cfg.k = cfg.k_mass = cfg.k_pwr = 0.0f;
  cfg.r_ba = d.r_ba; cfg.post_rise = d.post_rise;
  cfg.c_total = d.c_total; cfg.rba_dT0 = d.rba_dT0; cfg.loss_n = d.loss_n;
}

bool profileLoadNVS(uint8_t idx, ProfileData &d) {
  char key[12]; profileKey(idx, key);
  prefs.begin("blockheat", true);
  bool ok = prefs.isKey(key) && prefs.getBytesLength(key) == sizeof(d);
  if (ok) { prefs.getBytes(key, &d, sizeof(d)); ok = (d.version == PROF_VERSION); }
  prefs.end();
  return ok;
}

void profileSaveNVS(uint8_t idx, const ProfileData &d) {
  char key[12]; profileKey(idx, key);
  prefs.begin("blockheat", false);
  prefs.putBytes(key, &d, sizeof(d));
  prefs.end();
}

void profileSaveActiveId() {
  prefs.begin("blockheat", false);
  prefs.putUChar("prof_act", PROFILE_DEFS[prof_idx].id);
  prefs.end();
}

void profilePrintModel(const char *tag, const ProfileData &d) {
  if (d.k > 0.0f && d.r_ba > 0.0f && d.post_rise > 0.0f)
    Serial.printf("%s mass %.2f g  p_real %.1f W  k %.3f s/K  R_ba %.2f K/W  post_rise %.3f K"
                  "  C_total %.1f J/K  loss_n %.3f\n", tag, d.mass_g, d.p_real, d.k, d.r_ba,
                  d.post_rise, d.c_total, d.loss_n);
  else
    Serial.printf("%s mass %.2f g  p_real %.1f W  no model yet -> 'start' runs a learning run\n",
                  tag, d.mass_g, d.p_real);
}

/* Makes profile idx the active one: its NVS copy if there is one, else its
 * compiled line. Unsaved changes in cfg are discarded. */
void profileActivate(uint8_t idx, const char *why) {
  ProfileData d;
  if (profileLoadNVS(idx, d)) prof_src = "stored in NVS";
  else { profileFromDef(idx, d); prof_src = "compiled default"; }
  profileToCfg(d);
  prof_idx  = idx;
  model_src = fastReady() ? prof_src : "none";
  profileSaveActiveId();
  Serial.printf("[PROFILE] %s: #%u %s active (%s)\n", why, (unsigned)PROFILE_DEFS[idx].id,
                PROFILE_DEFS[idx].name, prof_src);
  char tag[16]; snprintf(tag, sizeof(tag), "[PROFILE]  ");
  profilePrintModel(tag, d);
  if (kIsLearned() && cfg.k < kBound())
    Serial.printf("[PROFILE] warning: k %.3f s/K is below the safety bound %.3f s/K for this mass\n"
                  "          and power -- check that this profile belongs to the attached block.\n",
                  cfg.k, kBound());
}

/* Boot, after the general config is loaded. A model stored by an older
 * firmware (no profiles yet) is copied into the profile with the same
 * mass_g and p_real, exact values, and that profile becomes active. */
void profileBoot() {
  int act = -1;
  if (fastReady()) {
    for (uint8_t i = 0; i < PROFILE_N; i++) {
      ProfileData d;
      if (profileLoadNVS(i, d)) continue;
      if (cfg.mass_g == PROFILE_DEFS[i].mass_g && cfg.p_real == PROFILE_DEFS[i].p_real) {
        profileFromCfg(d);
        profileSaveNVS(i, d);
        Serial.printf("[PROFILE] stored model copied into #%u %s (exact values)\n",
                      (unsigned)PROFILE_DEFS[i].id, PROFILE_DEFS[i].name);
        act = i;
        break;
      }
    }
  }
  if (act < 0) {
    prefs.begin("blockheat", true);
    int id = prefs.isKey("prof_act") ? prefs.getUChar("prof_act", PROFILE_DEFAULT_ID) : PROFILE_DEFAULT_ID;
    prefs.end();
    act = profileFind(id);
    if (act < 0) act = profileFind(PROFILE_DEFAULT_ID);
    if (act < 0) act = 0;
  }
  profileActivate((uint8_t)act, "boot");
}

/* 'profile' without argument */
void profileList() {
  Serial.println("[PROFILE] id  name        source            model");
  for (uint8_t i = 0; i < PROFILE_N; i++) {
    ProfileData d;
    bool nvs = profileLoadNVS(i, d);
    if (!nvs) profileFromDef(i, d);
    char tag[64];
    snprintf(tag, sizeof(tag), "[PROFILE] %c%2u %-11s %-17s", i == prof_idx ? '*' : ' ',
             (unsigned)PROFILE_DEFS[i].id, PROFILE_DEFS[i].name, nvs ? "NVS" : "compiled");
    profilePrintModel(tag, d);
  }
  Serial.println("[PROFILE] 'profile <id>' to switch; unsaved 'set' changes are discarded");
}

/* Prints a float as a C literal that reads back bit-exact: the shortest of
 * 6..9 significant digits that round-trips, with a decimal point or
 * exponent and an 'f' suffix. */
void fmtCFloat(char *b, size_t n, float v) {
  for (int prec = 6; prec <= 9; prec++) {
    snprintf(b, n, "%.*g", prec, v);
    if (strtof(b, nullptr) == v) break;
  }
  if (!strchr(b, '.') && !strchr(b, 'e') && !strchr(b, 'n') && !strchr(b, 'i'))
    strncat(b, ".0", n - strlen(b) - 1);
  strncat(b, "f", n - strlen(b) - 1);
}

/* 'export': the active profile as a PROFILE_DEFS line (exact values). */
void printExport() {
  if (!fastReady())
    Serial.println("[EXPORT] note: this profile has no complete model yet (k, R_ba or post_rise\n"
                   "         missing); the line below would start with a learning run.");
  ProfileData d; profileFromCfg(d);
  const float v[10] = {d.rref, d.cal_offset, d.mass_g, d.p_real, d.k, d.r_ba,
                       d.post_rise, d.c_total, d.rba_dT0, d.loss_n};
  char line[256];
  int pos = snprintf(line, sizeof(line), "  { %2u, \"%s\"", (unsigned)PROFILE_DEFS[prof_idx].id,
                     PROFILE_DEFS[prof_idx].name);
  for (uint8_t j = 0; j < 10; j++) {
    char b[24]; fmtCFloat(b, sizeof(b), v[j]);
    pos += snprintf(line + pos, sizeof(line) - pos, ", %s", b);
  }
  snprintf(line + pos, sizeof(line) - pos, " },");
  Serial.println("[EXPORT] replace this profile's line in PROFILE_DEFS with:");
  Serial.println(line);
  Serial.println("[EXPORT] end");
}

/* =======================================================================
 * phase entry
 * ==================================================================== */
void enterHold();
void cfgSave();
void printEnergy();

void enterPulse() {
  float gap = cfg.setpoint - t_now;
  if (gap <= handoverGap()) {
    Serial.printf("[HANDOVER] gap %.3f K (threshold %.2f K) -- HOLD closes the rest\n",
                  gap, handoverGap());
    enterHold();
    return;
  }

  if (pulse_count >= MAX_PULSES) {
    toFault("pulse limit reached without convergence");
    return;
  }

  float k  = kActive();
  uint32_t ms = (uint32_t)(k * gap * (1.0f - cfg.margin) * 1000.0f);
  if (ms > MAX_PULSE_MS) ms = MAX_PULSE_MS;
  if (ms < 50) { enterHold(); return; }

  pulse_t_start   = t_now;
  pulse_target_ms = ms;
  pulse_check_ms  = millis();
  pulse_log_ms    = millis();
  pulse_log_on_ms = 0;
  on_accum_ms     = 0;
  state           = PULSE;
  pulse_count++;

  Serial.printf("[PULSE %u] T %.2f  gap %.2f K  k %.3f s/K (%s)  t_on %.2f s\n",
                pulse_count, t_now, gap, k, kIsLearned() ? "learned" : "bound",
                ms / 1000.0f);
  gateOn();
}

/* FAST: one pulse, cut on the reading rather than settled in steps.
 *   cut_T  = setpoint - post_rise - fast_reserve
 * The on-time cap is the same energy budget as every other pulse, so even
 * if the cut never fires the block equilibrates below setpoint. */
void enterFastPulse() {
  float gap = cfg.setpoint - t_now;
  fast_cut_T = cfg.setpoint - cfg.post_rise - cfg.fast_reserve;

  float k  = kActive();
  uint32_t ms = (uint32_t)(k * gap * (1.0f - cfg.margin) * 1000.0f);
  fast_truncated = false;
  if (ms > MAX_PULSE_MS) { ms = MAX_PULSE_MS; fast_truncated = true; }

  pulse_t_start   = t_now;
  pulse_target_ms = ms;
  pulse_check_ms  = millis();
  pulse_log_ms    = millis();
  pulse_log_on_ms = 0;
  fast_prev_T     = t_now;
  fast_prev_ms    = millis();
  on_accum_ms     = 0;
  state           = PULSE;
  pulse_count++;

  Serial.printf("[FAST] T %.2f  gap %.2f K  cut at %.2f degC (setpoint - rise %.2f - reserve %.2f)\n",
                t_now, gap, fast_cut_T, cfg.post_rise, cfg.fast_reserve);
  Serial.printf("[FAST] energy cap %.1f s on-time  (k %.3f s/K)%s\n", ms / 1000.0f, k,
                fast_truncated ? "  -- capped at MAX_PULSE_MS, the pulse path finishes" : "");
  gateOn();
}

void enterSettle() {
  gateOff();
  state            = SETTLE;
  /* Reading at the moment the heater stopped: the reference for the
     post-cut rise. If it fails, the last pulse reading is older and lower,
     which overstates the rise -- the safe direction. */
  float Tc;
  bool cut_ok = readBlock(&Tc);
  settle_T_cut = cut_ok ? Tc : t_now;
  if (state == FAULT) return;
  if (cut_ok) logLine(Tc, 0.0f, 0.0f);         // first reading with the heater off
  settle_peak      = settle_T_cut;
  coast_flat_n     = 0;
  settle_began_ms  = millis();
  settle_sample_ms = millis();
  slope_ref_t      = t_now;
  slope_ref_ms     = millis();
  slope_kps        = 0.0f;
  slope_valid      = false;
  state            = SETTLE;
  Serial.printf("[%s] delivered %.2f s  T_cut %.3f degC\n",
                coast_active ? "COAST" : "SETTLE", on_accum_ms / 1000.0f, settle_T_cut);
}

void enterHold() {
  gateOff();
  on_accum_ms   = 0;          // discard the last pulse's on-time, else the
                              // first hold line reports it as a duty
  heatup_on_ms  = run_on_ms;  // everything before this was the heating phase
  hold_del_sum  = 0.0f;
  hold_del_n    = 0;
  hold_err_sum  = 0.0f;
  hold_sat_n    = 0;
  hold_T_sum    = 0.0f;
  hold_amb_sum  = 0.0f;
  transit_x     = 0.0f;
  hold_began_ms = hold_cycle_ms = millis();
  hold_integral = 0.0f;
  hold_duty     = 0.0f;
  hold_on_ms    = 0;
  state         = HOLD;
  t_handover_ms = millis() - run_began_ms;
  Serial.printf("[TIMING] handover to HOLD at %.1f s\n", t_handover_ms / 1000.0f);

  if (run_fast && cfg.r_ba > 0.0f)
    Serial.printf("[HOLD] duty_ff %.2f %%  (T_amb %.2f degC, R_ba %.2f K/W at %.1f K)"
                  "  energy debt %.0f J  (C %.1f J/K)\n",
                  holdFF() * 100.0f, run_amb, rbaAt(cfg.setpoint - run_amb),
                  cfg.setpoint - run_amb, debtJ(), cDebt());
  else
    Serial.printf("[HOLD] cool %.5f K/s  duty_ff %.2f %%  (k_loss %.3f s/K)\n",
                  cool_slope_kps, holdFF() * 100.0f, kForLoss());
}

/* =======================================================================
 * phase service
 * ==================================================================== */
void servicePulse() {
  uint32_t on_so_far = on_accum_ms + (gate_state ? (millis() - gate_on_since) : 0);
  if (on_so_far >= pulse_target_ms) { enterSettle(); return; }

  if (millis() - pulse_check_ms < PULSE_CHECK_MS) return;
  pulse_check_ms = millis();

  float T;
  if (!readBlock(&T)) { toFault("sensor lost during pulse"); return; }
  if (state == FAULT) return;

  /* Log the reading. duty_del here = energised time since the previous
     pulse reading / elapsed time; just below 1.0 because each read blanks
     the gate for ~105 ms. */
  {
    uint32_t on_now = on_accum_ms + (gate_state ? (millis() - gate_on_since) : 0);
    uint32_t span   = millis() - pulse_log_ms;
    float    del    = span > 0 ? (on_now - pulse_log_on_ms) / (float)span : 0.0f;
    pulse_log_ms    = millis();
    pulse_log_on_ms = on_now;
    logLine(T, 1.0f, del);
  }
  if (T >= cfg.setpoint - INTERLOCK_MARGIN) {
    Serial.println("[PULSE] cut by interlock");
    enterSettle();
    return;
  }

  /* FAST cut. Reads come every PULSE_CHECK_MS, i.e. ~2 K apart at full
   * power, too coarse to cut on. Instead the rate between the last two
   * reads predicts when the reading will reach cut_T, and the on-time
   * target is shortened to end there. */
  if (coast_active) {
    float dt_s = (millis() - fast_prev_ms) / 1000.0f;
    float rate = (dt_s > 0.0f) ? (T - fast_prev_T) / dt_s : 0.0f;   // K/s
    fast_prev_T  = T;
    fast_prev_ms = millis();
    if (T >= fast_cut_T) {
      Serial.printf("[FAST] cut at %.3f degC\n", T);
      enterSettle();
      return;
    }
    if (rate > 0.0f && T + rate * (PULSE_CHECK_MS / 1000.0f) >= fast_cut_T) {
      uint32_t on_now  = on_accum_ms + (gate_state ? (millis() - gate_on_since) : 0);
      uint32_t remain  = (uint32_t)((fast_cut_T - T) / rate * 1000.0f);
      if (on_now + remain < pulse_target_ms) {
        pulse_target_ms = on_now + remain;
        fast_truncated  = false;
        Serial.printf("[FAST] T %.3f  rate %.3f K/s  -> cut in %.2f s\n", T, rate, remain / 1000.0f);
      }
    }
  }
}

/* SETTLE terminates when the post-pulse RISE has stopped, not when the
 * temperature is flat. Flat never happens: once the block has equalised it
 * is cooling, which no "flat enough" test can satisfy. */
void serviceSettle() {
  if (millis() - settle_sample_ms < 1000) return;
  settle_sample_ms = millis();

  float T;
  if (!readBlock(&T)) return;     // stale reads with the heater off are not fatal
  if (state == FAULT) return;
  logLine(T, 0.0f, 0.0f);

  if (T > settle_peak) { settle_peak = T; coast_flat_n = 0; }
  else                   coast_flat_n++;

  /* FAST coast: no learning, no minimum time. Ends as soon as the reading
   * has stopped climbing, because HOLD must not add heat while the
   * cartridges are still releasing what the pulse put into them. */
  if (coast_active) {
    uint32_t el = millis() - settle_began_ms;
    if (coast_flat_n < COAST_FLAT_N && el < COAST_MAX_MS) return;
    coast_active = false;
    Serial.printf("[COAST] peak %.3f degC  (%+.3f K vs setpoint)  rise after cut %.3f K"
                  " (learned %.3f)  %.0f s\n",
                  settle_peak, settle_peak - cfg.setpoint, settle_peak - settle_T_cut,
                  cfg.post_rise, el / 1000.0f);
    /* Safety ratchet: a fast run whose reading rose further after the cut
       than the stored value raises it, so the next cut comes earlier. */
    float rise = settle_peak - settle_T_cut;
    if (rise > cfg.post_rise + 0.05f) {
      Serial.printf("[MODEL] post_rise raised %.3f -> %.3f K\n", cfg.post_rise, rise);
      cfg.post_rise = rise;
      cfgSave();
    }
    float gap = cfg.setpoint - T;
    if (fast_truncated && gap > FAST_MIN_GAP) {
      Serial.println("[FAST] pulse was capped -- finishing with learned pulses");
      enterPulse();
    } else {
      enterHold();
    }
    return;
  }

  uint32_t win = millis() - slope_ref_ms;
  if (win >= SLOPE_WINDOW_MS) {
    slope_kps    = (T - slope_ref_t) / (win / 1000.0f);   // K/s, signed
    slope_ref_t  = T;
    slope_ref_ms = millis();
    slope_valid  = true;
    if (slope_kps < 0.0f) cool_slope_kps = fabsf(slope_kps);
  }

  uint32_t elapsed = millis() - settle_began_ms;
  bool done    = slope_valid && (slope_kps < SETTLE_RISE_STOP) && (elapsed > SETTLE_MIN_MS);
  bool timeout = elapsed > SETTLE_MAX_MS;
  if (!done && !timeout) return;
  if (timeout) Serial.println("[SETTLE] timeout -- rise never stopped, check the sensor");

  /* LEARN:  k = t_on / dT   [s/K]
   * dT is corrected back to the end of the pulse, because the block loses
   * heat throughout the settle. Uncorrected, dT is understated and k comes
   * out too large. Over-correcting shortens pulses, which is safe. */
  float dT_raw  = T - pulse_t_start;
  float dT_corr = cool_slope_kps * (elapsed / 1000.0f);
  float dT      = dT_raw + dT_corr;

  /* Post-cut rise, for the fast model. Largest over the run's long pulses. */
  if (on_accum_ms >= POST_RISE_MIN_ON_MS) {
    float rise = settle_peak - settle_T_cut;
    if (rise > run_post_rise) run_post_rise = rise;
    Serial.printf("[RISE] after cut %.3f K  (peak %.3f, cut %.3f)\n", rise, settle_peak, settle_T_cut);
  }

  if (fastReady()) {
    /* Model learned: the plant is assumed unchanged, so pulses run in a
       fallback (warm start, capped fast pulse) do not move k. */
    Serial.println("[LEARN] frozen (model learned, 'reset' to relearn)");
  } else if (dT >= LEARN_MIN_DT) {
    float k_meas = (on_accum_ms / 1000.0f) / dT;
    if (isnan(k_first_run)) k_first_run = k_meas;
    float k_cap  = kActive() * cfg.k_maxgrow;      // growth capped, shrink free
    float k_new  = (k_meas > k_cap) ? k_cap : k_meas;
    if (k_new < 0.05f) k_new = 0.05f;
    kStore(k_new);
    Serial.printf("[LEARN] dT %.2f K (raw %.2f + loss %.2f)  k_meas %.3f  k %.3f s/K%s\n",
                  dT, dT_raw, dT_corr, k_meas, cfg.k,
                  (k_meas > k_cap) ? "  (growth capped, will correct next pulse)" : "");
  } else {
    Serial.printf("[LEARN] skipped, dT %.2f K below threshold\n", dT);
  }

  Serial.printf("[SETTLED] T %.3f  gap %.3f K  settle %.0f s  cool %.4f K/s\n",
                T, cfg.setpoint - T, elapsed / 1000.0f, cool_slope_kps);

  if ((cfg.setpoint - T) > handoverGap()) enterPulse();
  else {
    Serial.printf("[HANDOVER] gap %.3f K (threshold %.2f K) -- HOLD closes the rest\n",
                  cfg.setpoint - T, handoverGap());
    enterHold();
  }
}

/* Gate off-time is measured from gate_on_since, not from the start of the
 * cycle, because the cycle opens with a ~105 ms blanked read. */
void serviceHold() {
  if (gate_state && (millis() - gate_on_since) >= hold_on_ms) gateOff();
  if (millis() - hold_cycle_ms < HOLD_PERIOD_MS) return;

  hold_cycle_ms = millis();
  gateOff();

  /* on_accum_ms holds the real energised time of the cycle just ended --
     zero if the interlock refused it. This is the honest duty. */
  float duty_del = on_accum_ms / (float)HOLD_PERIOD_MS;
  on_accum_ms = 0;

  float T;
  if (!readBlock(&T)) return;
  if (state == FAULT) return;

  uint32_t in_hold = millis() - hold_began_ms;

  if (cfg.hold_s > 0 && in_hold > cfg.hold_s * 1000UL) {
    Serial.println("[HOLD] complete");
    if (hold_del_n > 0) {
      /* P_loss = duty_del * P_real      [W]
         R_ba   = dT_ambient / P_loss    [K/W]
         C_eff  = k_first_run * P_real   [J/K]
         All three use p_real UNMODIFIED -- the safety factor belongs to the
         bound, not to measurements. */
      float mean_del = hold_del_sum / hold_del_n;
      float amb_mean = hold_amb_sum / hold_del_n;    // = run_amb without a room sensor
      float dT_amb   = cfg.setpoint - amb_mean;
      float p_loss   = mean_del * cfg.p_real;
      Serial.println("---------------------------------------------");
      Serial.printf("[SUMMARY] duty_del    %.3f %%   over %u cycles (second half of hold)\n",
                    mean_del * 100.0f, (unsigned)hold_del_n);
      Serial.printf("[SUMMARY] P_real      %.2f W\n", cfg.p_real);
      Serial.printf("[SUMMARY] P_loss      %.3f W\n", p_loss);
      Serial.printf("[SUMMARY] dT_ambient  %.2f K   (setpoint %.2f - room %.2f, %s)\n",
                    dT_amb, cfg.setpoint, amb_mean,
                    run_room_live ? "measured, mean of the window" : "start estimate");
      if (p_loss > 0.0f)
        Serial.printf("[SUMMARY] R_ba        %.2f K/W\n", dT_amb / p_loss);
      float mean_err  = hold_err_sum / hold_del_n;
      float duty_cap  = (float)(HOLD_PERIOD_MS - HOLD_MIN_OFF_MS) / HOLD_PERIOD_MS;
      bool  saturated = hold_sat_n > hold_del_n / 20;
      bool  too_short = hold_del_n < 60;
      bool  off_targ  = mean_err > cfg.tol;
      if (saturated || too_short || off_targ) {
        Serial.println("[SUMMARY] *** P_loss and R_ba above are NOT VALID ***");
        if (saturated)
          Serial.printf("[SUMMARY]   duty hit the %.0f %% ceiling on %u of %u cycles -- the\n"
                        "[SUMMARY]   figure is that ceiling, not a measurement. P_loss is a\n"
                        "[SUMMARY]   LOWER BOUND; the heater cannot sustain this setpoint.\n",
                        duty_cap * 100.0f, (unsigned)hold_sat_n, (unsigned)hold_del_n);
        if (too_short)
          Serial.printf("[SUMMARY]   only %u cycles averaged -- raise hold_s to 600 or more.\n",
                        (unsigned)hold_del_n);
        if (off_targ)
          Serial.printf("[SUMMARY]   mean |error| %.3f K exceeds tol %.2f K -- the block was\n"
                        "[SUMMARY]   still converging, so this is not steady state.\n",
                        mean_err, cfg.tol);
      } else {
        Serial.printf("[SUMMARY] mean |err|   %.3f K   over the averaging window\n", mean_err);
      }
      if (!isnan(k_first_run))
        Serial.printf("[SUMMARY] C_eff       %.1f J/K  (k_pulse1 %.3f s/K)\n",
                      k_first_run * cfg.p_real, k_first_run);
      else
        Serial.println(run_fast ? "[SUMMARY] C_eff       n/a -- fast run, nothing learned"
                                : "[SUMMARY] C_eff       n/a -- no pulse was large enough to learn from");
      Serial.printf("[TIMING]  handover   %.1f s\n", t_handover_ms / 1000.0f);
      if (t_reach_ms > 0) {
        Serial.printf("[TIMING]  within tol %.1f s  (first)\n", t_reach_ms / 1000.0f);
        Serial.printf("[TIMING]  last out   %.1f s  (last reading outside tol)\n",
                      t_last_out_ms / 1000.0f);
      } else {
        Serial.println("[TIMING]  within tol never reached");
      }
      if (!isnan(run_T_max))
        Serial.printf("[SUMMARY] peak T      %.3f degC  (setpoint %+.3f K)\n",
                      run_T_max, run_T_max - cfg.setpoint);
      printEnergy();

      /* Complete the fast model from a LEARNING run: k is already stored,
       * R_ba and the post-cut rise come from this run. Saved immediately so
       * the next 'start' is fast. Only from a valid hold, and only while no
       * model exists -- a learned model is never overwritten except via
       * 'reset'. R_ba uses the start temperature as ambient, so the learning
       * run must start from a block at room temperature. */
      bool valid = !(saturated || too_short || off_targ) && p_loss > 0.0f;

      /* Room temperature implied by this hold: the loss law solved for T_amb.
         A check on the start estimate; large differences mean the room
         changed or the block was not at room temperature at 'start'. */
      if (run_fast && valid && cfg.r_ba > 0.0f) {
        float Ta = amb_mean;
        for (uint8_t it = 0; it < 6; it++) Ta = cfg.setpoint - p_loss * rbaAt(cfg.setpoint - Ta);
        Serial.printf("[AMB]     room from hold %.2f degC  (%s %.2f)\n", Ta,
                      run_room_live ? "measured" : "start estimate", amb_mean);
        if (fabsf(Ta - amb_mean) > 3.0f)
          Serial.println("[AMB]     note: heat loss here differs clearly from the learned model\n"
                         "[AMB]     (draught, outdoors, open enclosure). Control stays safe but the\n"
                         "[AMB]     approach is slower. Relearning here is optional, not required.");
      }

      if (!run_fast && !fastReady() && kIsLearned()) {
        if (valid && run_post_rise > 0.0f) {
          /* Energy balance over the whole run up to now:
               C_total = (E_delivered - E_loss) / (T_hold - T_start)
               E_loss  = integral(T - T_amb) dt / R_ba
             The block is in equilibrium after the hold, so this counts every
             attached part. Block #2 by hand: 137 J/K vs k*P_real 134 J/K. */
          float r0     = dT_amb / p_loss;
          float T_hold = hold_T_sum / hold_del_n;
          float e_del  = (run_on_ms / 1000.0f) * cfg.p_real;
          float c_tot  = (e_del - s_lin / r0) / (T_hold - run_start_T);
          cfg.r_ba      = r0;
          cfg.rba_dT0   = dT_amb;
          cfg.loss_n    = 1.0f;
          cfg.post_rise = run_post_rise;
          if (c_tot > 0.5f * kActive() * cfg.p_real && c_tot < 3.0f * kActive() * cfg.p_real)
            cfg.c_total = c_tot;
          else
            Serial.printf("[MODEL] C_total %.1f J/K implausible, not stored\n", c_tot);
          Serial.printf("[MODEL] learned: k %.3f s/K  R_ba %.2f K/W  post_rise %.3f K"
                        "  C_total %.1f J/K (k*P %.1f)\n",
                        cfg.k, cfg.r_ba, cfg.post_rise, cfg.c_total, kActive() * cfg.p_real);
          cfgSave();
          model_src = "learned this session";
          Serial.println("[MODEL] next 'start' uses the fast heat-up");
          if (cfg.c_total > 0.0f) {
            wfit_active   = true;
            wfit_start_ms = millis();
            wfit_win_ms   = 0;
            wfit_k        = 0;
            wf_n = wf_st = wf_sT = wf_stt = wf_stT = 0;
            Serial.println("[FIT] loss law: keep WATCH running for 60 min (ends by itself)");
          }
        } else {
          Serial.println("[MODEL] not completed -- needs a valid hold and one pulse >= 5 s;"
                         " the next run learns again");
        }
      }
      Serial.println("---------------------------------------------");
    }
    /* Heater is off from here on. WATCH just reports the block temperature
       so the free cool-down can be followed; 'stop' ends it. */
    watch_ms = millis();
    ambReset();
    state    = WATCH;
    Serial.printf("[WATCH] heater off, printing every %u s -- type 'stop' to end\n",
                  (unsigned)(WATCH_PERIOD_MS / 1000));
    return;
  }

  /* Averaging window: the second half of the hold, by which point the block
   * has settled into the interlock band. Averaging every delivered cycle,
   * zeros included, is what gives an exact heat-loss figure. */
  if (cfg.hold_s > 0 && in_hold > cfg.hold_s * 500UL) {
    hold_del_sum += duty_del;
    hold_del_n++;
    hold_T_sum   += T;
    hold_amb_sum += run_amb;
  }

  float err = cfg.setpoint - T;                        // K

  if (fabsf(err) > cfg.tol) t_last_out_ms = millis() - run_began_ms;
  if (t_reach_ms == 0 && err <= cfg.tol) {
    t_reach_ms = millis() - run_began_ms;
    Serial.printf("[TIMING] within tol (%.2f K) at %.1f s\n", cfg.tol, t_reach_ms / 1000.0f);
  }

  /* Conditional integration. Inside INTERLOCK_MARGIN of the setpoint the gate
   * is inhibited whatever the duty says, so the residual error cannot be
   * closed by integrating -- the term just winds up to its clamp and the
   * reported duty stops meaning anything. Freeze it in that band. */
  /* Fast runs: while the energy debt is still being repaid the integral
   * only acts within I_BAND_K of setpoint -- the debt does the approach, and
   * an integral wound up there would overshoot. Once the debt is closed it
   * acts at any error, so a lasting shortfall (draught, outdoors, weaker
   * supply) is always corrected. Its limit is 1.56 W plus the feedforward
   * power: a room losing up to twice the modelled heat is still held.
   * Learning runs keep the original integral (limit 1.56 W, always on). */
  bool  debt_open = run_fast && cfg.r_ba > 0.0f && cfg.post_rise > 0.0f &&
                    in_hold < DEBT_MAX_MS && debtJ() > 0.0f;
  float i_lim     = run_fast ? HOLD_I_LIMIT_W + holdFF() * cfg.p_real : HOLD_I_LIMIT_W;   // W
  bool  i_on      = T < cfg.setpoint - INTERLOCK_MARGIN &&
                    (!run_fast || !debt_open || fabsf(err) < I_BAND_K);
  if (i_on) hold_integral += HOLD_KI_W * err * (HOLD_PERIOD_MS / 1000.0f);   // W
  if (hold_integral >  i_lim) hold_integral =  i_lim;
  if (hold_integral < -i_lim) hold_integral = -i_lim;

  /* duty = feedforward + (P-term + I-term in W) / p_real */
  hold_duty = holdFF() + (HOLD_KP_W * err + hold_integral) / cfg.p_real;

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
  float ff_now = holdFF();
  if (debt_open) {
    float debt = debtJ();
    {
      float tau_tr = cfg.post_rise * kActive();                            // s
      float a      = expf(-(HOLD_PERIOD_MS / 1000.0f) / tau_tr);
      float lim    = (err + DEBT_OVER_K) / (RISE_FACTOR * cfg.post_rise);  // allowed x
      float e_max  = (lim - a * transit_x) / (1.0f - a);                   // allowed excess
      float excess = hold_duty > ff_now ? hold_duty - ff_now : 0.0f;
      float d      = debt / DEBT_TAU_S / cfg.p_real;                       // duty
      if (d > e_max - excess) d = e_max - excess;
      if (d > DEBT_DUTY_MAX) d = DEBT_DUTY_MAX;
      if (d > 0.0f) hold_duty += d;
    }
  }
  if (hold_duty < 0.0f) hold_duty = 0.0f;

  uint32_t max_on = HOLD_PERIOD_MS - HOLD_MIN_OFF_MS;
  hold_on_ms = (uint32_t)(hold_duty * HOLD_PERIOD_MS);
  if (hold_on_ms > max_on) hold_on_ms = max_on;
  if (T >= cfg.setpoint) hold_on_ms = 0;               // interlock

  if (hold_on_ms > 0) gateOn();

  /* Transit state: excess of what will actually be delivered this cycle. */
  if (run_fast && cfg.post_rise > 0.0f) {
    float a  = expf(-(HOLD_PERIOD_MS / 1000.0f) / (cfg.post_rise * kActive()));
    float ex = hold_on_ms / (float)HOLD_PERIOD_MS - ff_now;
    if (ex < 0.0f) ex = 0.0f;
    transit_x = a * transit_x + (1.0f - a) * ex;
  }

  /* Validity bookkeeping, same window as the duty average above. */
  if (cfg.hold_s > 0 && in_hold > cfg.hold_s * 500UL) {
    hold_err_sum += fabsf(err);
    if (hold_on_ms >= max_on) hold_sat_n++;
  }

  logLine(T, hold_duty, duty_del);   // one line per second
}

/* Loss-law fit from the learning run's cool-down.
 * Each 150 s window gives a cooling rate; with the heat capacity known the
 * loss at that temperature is P = C_total * |dT/dt|. Relative to the hold
 * point (dT0, P0 = dT0 / r_ba):
 *     ln(P / P0) = n * ln(dT / dT0)      ->  n = sum(x*y) / sum(x*x)
 * Needs at least 6 windows reaching below 60 % of dT0. */
void wfitFinalize() {
  wfit_active = false;
  float P0 = cfg.rba_dT0 / cfg.r_ba;
  float sxy = 0, sxx = 0, dmin = 1e9f;
  uint8_t used = 0;
  Serial.println("[FIT] window  dT[K]   P[W]   R_ba[K/W]");
  for (uint8_t j = 0; j < wfit_k; j++) {
    if (wfit_slope[j] >= 0.0f || wfit_dT[j] <= 1.0f) continue;
    float P = -wfit_slope[j] * cfg.c_total;
    float x = logf(wfit_dT[j] / cfg.rba_dT0), y = logf(P / P0);
    sxy += x * y; sxx += x * x; used++;
    if (wfit_dT[j] < dmin) dmin = wfit_dT[j];
    Serial.printf("[FIT] %5u  %6.2f  %6.3f  %6.2f\n", j, wfit_dT[j], P, wfit_dT[j] / P);
  }
  if (used >= 6 && dmin < 0.6f * cfg.rba_dT0 && sxx > 0.0f) {
    float n = sxy / sxx;
    if (n < 0.8f) n = 0.8f;
    if (n > 1.6f) n = 1.6f;
    cfg.loss_n = n;
    cfgSave();
    Serial.printf("[FIT] loss_n %.3f  (R_ba %.2f K/W at %.1f K, %.2f K/W at 10 K)\n",
                  n, cfg.r_ba, cfg.rba_dT0, rbaAt(10.0f));
    Serial.printf("[FIT] model complete for #%u %s ('export' prints it as a code line)\n",
                  (unsigned)PROFILE_DEFS[prof_idx].id, PROFILE_DEFS[prof_idx].name);
  } else {
    Serial.printf("[FIT] not enough cool-down data (%u windows, lowest %.1f K) -- loss_n stays %.2f\n",
                  used, used ? dmin : 0.0f, cfg.loss_n);
  }
}

/* WATCH: heater off, temperature only. Entered automatically when a hold
 * finishes, left with 'stop'. After a learning run it also fits the loss
 * law and ends by itself after WFIT_MAX_MS. */
void serviceWatch() {
  gateOff();
  if (millis() - watch_ms < WATCH_PERIOD_MS) return;
  watch_ms = millis();
  float T;
  if (!readBlock(&T)) return;
  if (cfg.log_csv) logLine(T, 0.0f, 0.0f);
  else Serial.printf("[WATCH] %8.1f s  T %8.3f degC  room %6.2f\n",
                     (millis() - run_began_ms) / 1000.0f, T, roomValid() ? room_T : NAN);

  if (!wfit_active) return;
  uint32_t el = millis() - wfit_start_ms;
  if (el >= WFIT_SKIP_MS) {
    if (wfit_win_ms == 0) wfit_win_ms = millis();
    float t = (millis() - wfit_win_ms) / 1000.0f;
    wf_n += 1; wf_st += t; wf_sT += T; wf_stt += t * t; wf_stT += t * T;
    if (millis() - wfit_win_ms >= WFIT_WIN_MS && wfit_k < WFIT_MAX_WIN) {
      float den = wf_n * wf_stt - wf_st * wf_st;
      if (den > 0.0f) {
        wfit_slope[wfit_k] = (wf_n * wf_stT - wf_st * wf_sT) / den;
        wfit_dT[wfit_k]    = wf_sT / wf_n - run_amb;
        wfit_k++;
      }
      wfit_win_ms = millis();
      wf_n = wf_st = wf_sT = wf_stt = wf_stT = 0;
    }
  }
  if (el >= WFIT_MAX_MS) {
    wfitFinalize();
    state = IDLE;
    ambReset();
    Serial.println("[WATCH] learning complete -- idle");
  }
}

/* IDLE: heater off; the block is read every 2 s so its drift is known at
 * 'start'. Nothing is printed. */
void serviceIdle() {
  gateOff();
  if (millis() - idle_ms < AMB_SAMPLE_MS) return;
  idle_ms = millis();
  float T;
  readBlock(&T);
}

void beginRun(float T);

/* PRESTART: 'start' arrived without 60 s of drift history (just powered
 * up, or a run just ended). Collect it, then start. */
void servicePrestart() {
  gateOff();
  if (millis() - idle_ms < AMB_SAMPLE_MS) return;
  idle_ms = millis();
  float T;
  if (!readBlock(&T)) return;
  if (amb_n >= AMB_MIN_N) beginRun(T);
}

/* =======================================================================
 * configuration persistence
 * ==================================================================== */
void cfgSave() {
  prefs.begin("blockheat", false);
  prefs.putBytes("cfg", &cfg, sizeof(cfg));
  prefs.end();
  ProfileData d;
  profileFromCfg(d);
  profileSaveNVS(prof_idx, d);
  prof_src = "stored in NVS";
  Serial.printf("[NVS] saved (profile #%u %s)\n", (unsigned)PROFILE_DEFS[prof_idx].id,
                PROFILE_DEFS[prof_idx].name);
}

void cfgLoad() {
  prefs.begin("blockheat", true);
  bool have = prefs.isKey("cfg") && prefs.getBytesLength("cfg") == sizeof(cfg);
  if (have) {
    Cfg tmp;
    prefs.getBytes("cfg", &tmp, sizeof(tmp));
    if (tmp.version == CFG_VERSION) cfg = tmp;
    else { have = false; Serial.println("[NVS] stored config is an older version, ignored"); }
  }
  prefs.end();
  Serial.println(have ? "[NVS] config loaded" : "[NVS] no stored config, using defaults");
  if (have && cfg.k > 0.0f && !kIsLearned())
    kInvalidate("stored k was learned against a different mass or power");
  profileBoot();
}

/* Energy accounting for the run. E = P_real * t_on, where t_on is the total
 * time the gate was actually high. Reported in joules and watt-hours; the
 * latter is what a battery is sized in. */
void printEnergy() {
  float t_run   = (millis() - run_began_ms) / 1000.0f;          // s
  float e_total = (run_on_ms    / 1000.0f) * cfg.p_real;        // J
  float e_heat  = (heatup_on_ms / 1000.0f) * cfg.p_real;        // J
  float e_hold  = e_total - e_heat;                             // J
  Serial.printf("[ENERGY]  heat-up    %7.0f J  (%.2f Wh)  over %.0f s on-time\n",
                e_heat, e_heat / 3600.0f, heatup_on_ms / 1000.0f);
  Serial.printf("[ENERGY]  hold       %7.0f J  (%.2f Wh)  over %.0f s on-time\n",
                e_hold, e_hold / 3600.0f, (run_on_ms - heatup_on_ms) / 1000.0f);
  Serial.printf("[ENERGY]  total      %7.0f J  (%.3f Wh)\n", e_total, e_total / 3600.0f);
  if (t_run > 0.0f)
    Serial.printf("[ENERGY]  mean power %7.2f W   over %.0f s elapsed\n", e_total / t_run, t_run);
}

void printStatus() {
  Serial.println("---------------------------------------------");
  Serial.printf("state       %s%s%s\n", STATE_NAME[state],
                state == FAULT ? "  -- " : "", state == FAULT ? fault_msg : "");
  if (isnan(t_now))
    Serial.println("T           no valid reading -- check the MAX31865 wiring");
  else
    Serial.printf("T           %.3f degC  (%s)\n", t_now,
                  status_fresh ? "read now" : "last controller reading, run in progress");
  Serial.printf("setpoint    %.2f degC   tol %.2f K\n", cfg.setpoint, cfg.tol);
  Serial.printf("mass_g      %.1f g\n", cfg.mass_g);
  Serial.printf("p_real      %.2f W   (bound assumes %.2f W, x%.2f safety)\n",
                cfg.p_real, pAssumed(), P_SAFETY);
  Serial.printf("k_bound     %.3f s/K\n", kBound());
  Serial.printf("k_active    %.3f s/K  (%s)\n", kActive(),
                kIsLearned() ? "learned" : "bound, not yet learned");
  Serial.printf("cool_slope  %.5f K/s\n", cool_slope_kps);
  Serial.printf("C_total     %.1f J/K   loss_n %.3f  (R_ba %.2f K/W at %.1f K)\n",
                cfg.c_total, cfg.loss_n, cfg.r_ba, cfg.rba_dT0);
  if (roomValid())
    Serial.printf("room        %.2f degC  (%s, raw %.2f, %u s old)\n",
                  room_T, ROOM_WHERE, room_raw, (unsigned)((millis() - room_ms) / 1000));
  else
    Serial.printf("room        no valid %s reading (%s) -- drift estimate used\n",
                  ROOM_WHERE, room_err[0] ? room_err : "not read yet");
  if (amb_n >= 2 && !isnan(t_now))
    Serial.printf("drift       %+.4f K/min robust (%+.4f least squares) over %u s  -> room estimate %.2f degC\n",
                  ambSlope() * 60.0f, ambSlopeLS() * 60.0f,
                  (unsigned)((amb_n - 1) * AMB_SAMPLE_MS / 1000), ambEstimate(t_now, ambSlope()));
  if (rtd_glitch_n)
    Serial.printf("rtd         %lu glitch(es) rejected since boot, last %+.2f K, %lu s ago\n",
                  (unsigned long)rtd_glitch_n, rtd_glitch_dK,
                  (unsigned long)((millis() - rtd_glitch_ms) / 1000));
  else
    Serial.println("rtd         no glitches since boot");
  if (fastReady())
    Serial.printf("mode        FAST%s  R_ba %.2f K/W  post_rise %.3f K  reserve %.2f K"
                  "  -> cut at %.2f degC\n", cfg.fast_enable ? "" : " (disabled by 'set fast 0')",
                  cfg.r_ba, cfg.post_rise, cfg.fast_reserve,
                  cfg.setpoint - cfg.post_rise - cfg.fast_reserve);
  else
    Serial.printf("mode        LEARNING  (k %s, R_ba %s, post_rise %s)\n",
                  kIsLearned() ? "ok" : "missing", cfg.r_ba > 0.0f ? "ok" : "missing",
                  cfg.post_rise > 0.0f ? "ok" : "missing");
  Serial.printf("profile     #%u %s  (%s, model %s)\n", (unsigned)PROFILE_DEFS[prof_idx].id,
                PROFILE_DEFS[prof_idx].name, prof_src, model_src);
  Serial.printf("rref        %.1f ohm   cal_offset %+.3f K\n", cfg.rref, cfg.cal_offset);
  Serial.printf("pressure    XGZP6847D %s   span %.0f Pa (new chip)   K %.0f (old chip)\n",
                xgzName(), press_span, press_k);
  Serial.printf("hold_s      %u s       log %s\n", (unsigned)cfg.hold_s, cfg.log_csv ? "csv" : "text");
  Serial.printf("handover    %.2f K     (adaptive, %.1f..%.1f K)  learn_min %.2f K\n",
                handoverGap(), HANDOVER_GAP_MIN, HANDOVER_GAP_MAX, LEARN_MIN_DT);
  Serial.printf("abort at    %.1f degC  (compile-time)\n", ABORT_TEMP_C);
  Serial.printf("outputs     heat %s   pump %s   stat %s   red %u %%   blue %u %%\n",
                manual_heat ? "ON (manual)" : (gate_state ? "ON (run)" : "off"),
                out_pump ? "ON" : "off", out_stat ? "ON" : "off",
                (unsigned)out_red, (unsigned)out_blue);
  Serial.println("---------------------------------------------");
}

/* 'status': takes a fresh block reading first whenever no run is active.
 * During a run the controller reads every 1-2 s itself, and an extra read
 * here would cut short a heater on-time, so the last reading is shown. */
void statusCmd() {
  bool idle_like = (state == IDLE || state == WATCH || state == PRESTART || state == FAULT);
  status_fresh = false;
  if (idle_like) { float T; status_fresh = readBlock(&T); }
  printStatus();
}

/* =======================================================================
 * manual outputs: pump, STAT LED, red and blue LED (J12)
 *
 *   pump on|off      IO11: pump runs at the RV3 setting / control wire 0 V.
 *                    Plain high/low only: PWM on IO11 would reach the pump
 *                    wire as PWM.
 *   stat on|off      IO2, green STAT LED
 *   red  on|off|0-100   IO0, brightness in %, PWM 1 kHz (100 = steady on)
 *   blue on|off|0-100   IO7, same
 *   Without an argument each command toggles. 'out' prints all four.
 *   Red and blue are never on together: switching one on switches the
 *   other off. The current at full brightness is set by RV1/RV2.
 * ==================================================================== */
static const uint32_t LED_PWM_HZ   = 1000;
static const uint8_t  LED_PWM_BITS = 8;

void ledWritePct(uint8_t pin, uint8_t pct) {
  uint32_t max = (1UL << LED_PWM_BITS) - 1;
  ledcWrite(pin, (uint32_t)pct * max / 100);    // core 3.x: max value = steady on
}

void outputsInit() {
  pinMode(PIN_PUMP, OUTPUT);  digitalWrite(PIN_PUMP, LOW);   // pump control wire to 0 V
  pinMode(PIN_STAT, OUTPUT);  digitalWrite(PIN_STAT, LOW);
  ledcAttach(PIN_LED_RED,  LED_PWM_HZ, LED_PWM_BITS);
  ledcAttach(PIN_LED_BLUE, LED_PWM_HZ, LED_PWM_BITS);
  ledWritePct(PIN_LED_RED, 0);
  ledWritePct(PIN_LED_BLUE, 0);
  out_pump = out_stat = false;
  out_red = out_blue = 0;
}

void outputsPrint() {
  Serial.printf("[OUT] pump %s   stat %s   red %u %%   blue %u %%\n",
                out_pump ? "ON" : "off", out_stat ? "ON" : "off",
                (unsigned)out_red, (unsigned)out_blue);
}

void pumpSet(bool on) { out_pump = on; digitalWrite(PIN_PUMP, on ? HIGH : LOW); }
void statSet(bool on) { out_stat = on; digitalWrite(PIN_STAT, on ? HIGH : LOW); }

void ledSet(bool red, uint8_t pct) {
  if (pct > 100) pct = 100;
  if (red) { out_red  = pct; if (pct) red_last  = pct; ledWritePct(PIN_LED_RED,  pct); }
  else     { out_blue = pct; if (pct) blue_last = pct; ledWritePct(PIN_LED_BLUE, pct); }
  if (pct > 0 && (red ? out_blue : out_red) > 0) {          // never both on
    if (red) { out_blue = 0; ledWritePct(PIN_LED_BLUE, 0); }
    else     { out_red  = 0; ledWritePct(PIN_LED_RED,  0); }
    Serial.printf("[OUT] %s switched off (red and blue are never on together)\n",
                  red ? "blue" : "red");
  }
}

/* "", "on", "off", "1", "0" -> 1 on, 0 off, 2 toggle, -1 unknown */
int parseSwitch(const String &a) {
  if (a.length() == 0)        return 2;
  if (a == "on"  || a == "1") return 1;
  if (a == "off" || a == "0") return 0;
  return -1;
}

/* Handles pump / stat / red / blue / out. false = not one of these. */
bool handleOutputCmd(const String &line) {
  int sp = line.indexOf(' ');
  String cmd = sp < 0 ? line : line.substring(0, sp);
  String arg = sp < 0 ? String("") : line.substring(sp + 1);
  arg.trim(); arg.toLowerCase();

  if (cmd == "out" || cmd == "outputs") { outputsPrint(); return true; }

  if (cmd == "pump" || cmd == "stat") {
    int v = parseSwitch(arg);
    if (v < 0) { Serial.printf("[CMD] usage: %s [on|off]\n", cmd.c_str()); return true; }
    bool cur = (cmd == "pump") ? out_pump : out_stat;
    bool on  = (v == 2) ? !cur : (v == 1);
    if (cmd == "pump") pumpSet(on); else statSet(on);
    outputsPrint();
    return true;
  }

  if (cmd == "red" || cmd == "blue") {
    bool red = (cmd == "red");
    uint8_t cur = red ? out_red : out_blue, last = red ? red_last : blue_last;
    int v = parseSwitch(arg);
    int pct;
    if      (v == 2) pct = cur ? 0 : last;
    else if (v == 1) pct = last;
    else if (v == 0) pct = 0;
    else {
      char *end; long n = strtol(arg.c_str(), &end, 10);
      if (*end != 0 || n < 0 || n > 100) {
        Serial.printf("[CMD] usage: %s [on|off|0-100]\n", cmd.c_str()); return true;
      }
      pct = (int)n;
    }
    ledSet(red, (uint8_t)pct);
    outputsPrint();
    return true;
  }
  return false;
}

/* =======================================================================
 * manual heater ('heat on|off', see MANUAL HEATER in the header)
 * ==================================================================== */
static const uint32_t MANUAL_MAX_ON_MS  = 90000;   // on-time per 'heat on', = MAX_PULSE_MS
static const uint32_t MANUAL_PERIOD_MS  = 1000;    // read + print interval

void manualStop(const char *why) {
  manual_heat = false;
  gateOff();
  Serial.printf("[MANUAL] heater OFF: %s  (on-time %.1f s; still printing, 'heat off' or 'stop' to end)\n",
                why, on_accum_ms / 1000.0f);
}

void manualHeat(bool on) {
  if (!on) {
    bool was_manual = (state == MANUAL);
    bool was_run    = (state == PULSE || state == SETTLE || state == HOLD || state == PRESTART);
    manual_heat = false;
    gateOff();
    if (was_manual) {
      state = IDLE;
      Serial.printf("[MANUAL] heater OFF -- idle  (on-time %.1f s, %.0f J)\n",
                    run_on_ms / 1000.0f, run_on_ms / 1000.0f * cfg.p_real);
    } else if (was_run) {
      state = IDLE;
      Serial.println("[CMD] run stopped by 'heat off' -- heater off");
    } else {
      Serial.println("[MANUAL] heater is off");
    }
    return;
  }

  if (state == FAULT) { Serial.println("[CMD] clear the fault first ('clearfault')"); return; }
  if (state != IDLE && state != WATCH && state != MANUAL) {
    Serial.println("[CMD] a run is active -- 'stop' first"); return;
  }
  if (state == WATCH && wfit_active) {
    Serial.println("[CMD] the loss-law fit is still running -- 'stop' first"); return;
  }
  float T;
  if (!readBlock(&T)) { Serial.println("[CMD] no sensor reading, heater stays off"); return; }
  if (state == FAULT) return;
  if (T >= cfg.setpoint - INTERLOCK_MARGIN) {
    Serial.printf("[CMD] block %.3f degC is at or above setpoint %.2f - %.2f K, heater stays off\n",
                  T, cfg.setpoint, INTERLOCK_MARGIN);
    return;
  }
  if (state != MANUAL) {
    state         = MANUAL;
    ambReset();                  // the drift history no longer describes a block at rest
    run_began_ms  = millis();
    run_on_ms     = 0;
  }
  on_accum_ms    = 0;            // on-time limit counts per 'heat on'
  manual_read_ms = millis();
  manual_heat    = true;
  gateOn();
  Serial.printf("[MANUAL] heater ON  at %.3f degC  (cuts at %.2f degC or after %u s on-time)\n",
                T, cfg.setpoint - INTERLOCK_MARGIN, (unsigned)(MANUAL_MAX_ON_MS / 1000));
}

void serviceManual() {
  uint32_t on_ms = on_accum_ms + (gate_state ? millis() - gate_on_since : 0);
  if (manual_heat && on_ms >= MANUAL_MAX_ON_MS) manualStop("on-time limit reached");

  if (millis() - manual_read_ms < MANUAL_PERIOD_MS) return;
  manual_read_ms = millis();

  float T;
  if (!readBlock(&T)) {                 // readBlock already switched the gate off
    if (manual_heat) manualStop("no valid sensor reading");
    return;
  }
  if (state == FAULT) { manual_heat = false; return; }
  if (manual_heat) {
    gateOn();                            // re-checks the setpoint interlock
    if (!gate_state) manualStop("setpoint interlock");
  }
  on_ms = on_accum_ms + (gate_state ? millis() - gate_on_since : 0);
  if (cfg.log_csv) logLine(T, manual_heat ? 1.0f : 0.0f, manual_heat ? 1.0f : 0.0f);
  else Serial.printf("[MANUAL] %7.1f s  T %8.3f degC  heater %s  on-time %5.1f s  room %6.2f\n",
                     (millis() - run_began_ms) / 1000.0f, T, manual_heat ? "ON " : "off",
                     on_ms / 1000.0f, roomValid() ? room_T : NAN);
}

/* =======================================================================
 * serial commands
 * ==================================================================== */
void handleSet(const String &name, float v) {
  if      (name == "rref")       cfg.rref = v;
  else if (name == "rnom")       cfg.rnom = v;
  else if (name == "cal_offset") cfg.cal_offset = v;
  else if (name == "mass_g")   { cfg.mass_g = v;   kInvalidate("mass_g changed"); }
  else if (name == "p_real") {
    if (v < 1.0f || v > 200.0f) { Serial.println("[CMD] p_real must be 1..200 W"); return; }
    cfg.p_real = v; kInvalidate("p_real changed");
  }
  else if (name == "p_heater") {
    Serial.println("[CMD] p_heater was replaced by p_real: enter the MEASURED power,");
    Serial.println("      the firmware adds its own safety margin");
    return;
  }
  else if (name == "setpoint")   cfg.setpoint = v;   // k survives: not setpoint-dependent
  else if (name == "tol")        cfg.tol = v;
  else if (name == "margin")     cfg.margin = v;
  else if (name == "k_maxgrow")  cfg.k_maxgrow = v;
  else if (name == "hold_s")     cfg.hold_s = (uint32_t)v;
  else if (name == "fast_reserve") {
    if (v < FAST_RESERVE_MIN) { Serial.printf("[CMD] fast_reserve must be >= %.1f K\n", FAST_RESERVE_MIN); return; }
    cfg.fast_reserve = v;
  }
  else if (name == "fast")       cfg.fast_enable = (v != 0);
  else if (name == "filt50")   { cfg.filt50 = (v != 0); sensor.enable50Hz(cfg.filt50); }
  else if (name == "press_k") {
    if (v < 0.0f) { Serial.println("[CMD] press_k must be >= 0 (0 = raw counts)"); return; }
    press_k = v; pressSaveSettings();      // stored at once, no 'save' needed
  }
  else if (name == "press_span") {
    if (v <= 0.0f) { Serial.println("[CMD] press_span must be > 0 Pa (PMAX - PMIN)"); return; }
    press_span = v; pressSaveSettings();
  }
  else { Serial.println("[CMD] unknown parameter"); return; }
  Serial.printf("[CFG] %s = %.4f\n", name.c_str(), v);
}

/* Starts a run. The room temperature comes from the heater-off drift:
 * a learning run needs the block at room temperature (it measures R_ba
 * against it); a fast run corrects for a block still cooling or warming. */
void beginRun(float T) {
  float slope = ambSlope();
  bool learning = !(fastReady() && cfg.fast_enable && (cfg.setpoint - T) >= FAST_MIN_GAP);
  if (!fastReady() && (cfg.hold_s == 0 || cfg.hold_s < 1200)) {
    state = IDLE;
    Serial.println("[START] refused: a learning run needs hold_s >= 1200 (1800 recommended) --\n"
                   "        a shorter hold is not yet steady and gives a wrong R_ba.");
    return;
  }
  if (!fastReady() && fabsf(slope) > AMB_SLOPE_LEARN) {
    state = IDLE;
    Serial.printf("[START] refused: block still drifting %+.3f K/min (limit %.3f) -- a learning run\n"
                  "        must start at room temperature. Wait and 'start' again.\n",
                  slope * 60.0f, AMB_SLOPE_LEARN * 60.0f);
    ambReport(12);
    return;
  }
  run_room_live = roomValid();
  if (run_room_live) {
    run_amb = room_T;
    if (amb_n >= AMB_MIN_N)
      Serial.printf("[AMB] room %.2f degC (" ROOM_NAME ", measured)   drift estimate %.2f degC\n",
                    run_amb, learning ? T : ambEstimate(T, slope));
    else
      Serial.printf("[AMB] room %.2f degC (" ROOM_NAME ", measured)\n", run_amb);
    if (learning && fabsf(T - run_amb) > ROOM_WARN_K)
      Serial.printf("[AMB] warning: block %.2f degC differs from room by %+.2f K although it is\n"
                    "      not drifting. Check that the room sensor is in free air, away from\n"
                    "      the block, the supply and the board. The run continues.\n",
                    T, T - run_amb);
  } else {
    run_amb = learning ? T : ambEstimate(T, slope);
    Serial.printf("[AMB] no room sensor -- drift %+.4f K/min over %u s  -> room %.2f degC%s\n",
                  slope * 60.0f, (unsigned)((amb_n - 1) * AMB_SAMPLE_MS / 1000), run_amb,
                  learning ? " (learning: start reading)" : "");
  }

  run_began_ms   = millis();
  if (cfg.log_csv) Serial.println(CSV_HEADER);   // one header per run
  state = IDLE;                                  // t = 0 line is logged as IDLE
  logLine(T, 0.0f, 0.0f);                        // t = 0 reading
  run_start_T    = T;
  k_first_run    = NAN;
  t_handover_ms  = 0;
  t_reach_ms     = 0;
  t_last_out_ms  = 0;
  run_T_max      = NAN;
  run_on_ms      = 0;
  heatup_on_ms   = 0;
  pulse_count    = 0;
  cool_slope_kps = 0.0f;
  run_post_rise  = 0.0f;
  e_loss_J       = 0.0f;
  s_lin          = 0.0f;
  int_prev_T     = NAN;
  coast_active   = false;
  fast_truncated = false;
  wfit_active    = false;
  run_fast = fastReady() && cfg.fast_enable && (cfg.setpoint - T) >= FAST_MIN_GAP;
  if (T >= cfg.setpoint) { Serial.println("[CMD] already at setpoint"); enterHold(); return; }
  Serial.printf("[PROFILE] run uses #%u %s -- results are saved there\n",
                (unsigned)PROFILE_DEFS[prof_idx].id, PROFILE_DEFS[prof_idx].name);
  Serial.printf("[START] T %.2f  k %.3f s/K (%s)  mode %s\n",
                T, kActive(), kIsLearned() ? "learned" : "bound",
                run_fast ? "FAST" : (fastReady() ? "pulse path (gap below fast minimum or fast off)"
                                                 : "LEARNING"));
  ambReset();
  if (run_fast) { coast_active = true; enterFastPulse(); }
  else          enterPulse();
}

void handleSerial() {
  if (!Serial.available()) return;
  String line = Serial.readStringUntil('\n');
  line.trim();
  if (line.length() == 0) return;

  if (line == "stop") {
    bool was_watching = (state == WATCH);
    if (was_watching && wfit_active) wfitFinalize();
    gateOff(); state = IDLE;
    manual_heat = false;
    Serial.println("[CMD] stopped");
    /* Energy only for a run cut short. Leaving WATCH is not a run ending --
       the summary already printed it. */
    if (run_on_ms > 0 && !was_watching) printEnergy();
  }
  else if (line == "start") {
    if (state == FAULT) { Serial.println("[CMD] clear the fault first"); return; }
    if (state != IDLE && state != WATCH) {
      Serial.println("[CMD] already running, 'stop' first"); return;
    }
    if (state == WATCH && wfit_active) wfitFinalize();
    float T;
    if (!readBlock(&T)) { Serial.println("[CMD] no sensor, refusing to start"); return; }
    if (state == FAULT) return;
    /* The drift history is needed for a learning run (it must start from a
       block at rest) and as the room estimate when there is no sensor. */
    if (amb_n < AMB_MIN_N && (!fastReady() || !roomValid())) {
      state = PRESTART;
      Serial.printf("[START] measuring heater-off drift for room temperature, ~%u s\n",
                    (unsigned)((AMB_MIN_N - amb_n) * AMB_SAMPLE_MS / 1000));
      return;
    }
    beginRun(T);
  }
  else if (line == "status")  statusCmd();
  else if (line == "drift")   ambReport(30);
  else if (line == "save")    cfgSave();
  else if (line == "load")    cfgLoad();
  else if (line == "reset") {
    kInvalidate("explicit reset");
    cool_slope_kps = 0.0f;
    Serial.println("[CMD] learned state cleared ('save' to persist)");
  }
  else if (line == "export")  printExport();
  else if (line == "profile" || line == "profiles") profileList();
  else if (line.startsWith("profile ")) {
    String arg = line.substring(8); arg.trim();
    if (state != IDLE && state != WATCH) {
      Serial.println("[CMD] not during a run -- 'stop' first"); return;
    }
    if (wfit_active) {
      Serial.printf("[CMD] the loss-law fit for #%u %s is still running; it ends by itself or\n"
                    "      with 'stop' (the result is saved to #%u first)\n",
                    (unsigned)PROFILE_DEFS[prof_idx].id, PROFILE_DEFS[prof_idx].name,
                    (unsigned)PROFILE_DEFS[prof_idx].id);
      return;
    }
    if (arg == "default") {
      ProfileData d; profileFromDef(prof_idx, d);
      profileToCfg(d);
      model_src = fastReady() ? "compiled default" : "none";
      cfgSave();
      Serial.printf("[PROFILE] #%u %s reset to its PROFILE_DEFS line\n",
                    (unsigned)PROFILE_DEFS[prof_idx].id, PROFILE_DEFS[prof_idx].name);
      return;
    }
    int idx = profileFind(arg.toInt());
    if (arg.length() == 0 || idx < 0) {
      Serial.println("[CMD] unknown profile id -- 'profile' lists them"); return;
    }
    if (state == WATCH) { gateOff(); state = IDLE; }
    profileActivate((uint8_t)idx, "command");
  }
  else if (line == "clearfault") {
    gateOff(); fault_msg[0] = 0; state = IDLE;
    Serial.println("[CMD] fault cleared");
  }
  else if (line == "i2cscan" || line == "i2c") i2cScan();
  else if (line == "monitor") {
    float T;
    if (readBlock(&T)) Serial.printf("T = %.3f degC   room = %.2f degC\n", T,
                                     roomValid() ? room_T : NAN);
    pressPrint();
  }
  else if (line == "log csv")  { cfg.log_csv = true;  Serial.println(CSV_HEADER); }
  else if (line == "log text") { cfg.log_csv = false; Serial.println("[CMD] text logging"); }
  else if (line.startsWith("cal ")) {
    float actual = line.substring(4).toFloat();
    float T;
    if (!readBlock(&T)) { Serial.println("[CMD] no reading"); return; }
    cfg.cal_offset += (actual - T);
    Serial.printf("[CAL] cal_offset = %+.3f K  ('save' to persist)\n", cfg.cal_offset);
  }
  else if (line.startsWith("set ")) {
    int s1 = line.indexOf(' ');
    int s2 = line.indexOf(' ', s1 + 1);
    if (s2 < 0) { Serial.println("[CMD] usage: set <name> <value>"); return; }
    handleSet(line.substring(s1 + 1, s2), line.substring(s2 + 1).toFloat());
  }
  else if (line == "heat" || line.startsWith("heat ")) {
    String a = line.substring(4); a.trim(); a.toLowerCase();
    int v = parseSwitch(a);
    if (v < 0) Serial.println("[CMD] usage: heat [on|off]");
    else manualHeat(v == 2 ? !manual_heat : v == 1);
  }
  else if (handleOutputCmd(line)) { }
  else Serial.println("[CMD] start stop status monitor reset save load clearfault "
                      "profile [id|default] export set <n> <v> | cal <T> | log csv|text\n"
                      "      i2cscan  heat [on|off]  pump [on|off]  stat [on|off]  red|blue [on|off|0-100]  out");
}

/* =======================================================================
 * setup / loop
 * ==================================================================== */
void setup() {
  /* Gate driven low first. Between reset and this line the pin floats and
     only the UCC27511's internal input pull-down (plus R10 on the MOSFET
     gates) holds the heater off. */
  pinMode(PIN_HEATER, OUTPUT);
  digitalWrite(PIN_HEATER, LOW);
  outputsInit();                    // pump, STAT, red, blue: all off
  pinMode(PIN_J10_CS, OUTPUT);      // keep the J10 device off the shared SPI bus
  digitalWrite(PIN_J10_CS, HIGH);

  Serial.begin(115200);
  Serial.setTimeout(20);          // readStringUntil must not stall the loop
  uint32_t t0 = millis();
  while (!Serial && (millis() - t0) < SERIAL_WAIT_MS) { }   // bounded

  sensor.begin(MAX31865_2WIRE);
  /* One step below default drive on the SPI clock and data lines: cleaner
     edges at the end of a J10 cable (board README, SPI simulation). */
  gpio_set_drive_capability((gpio_num_t)PIN_SCK,    GPIO_DRIVE_CAP_1);
  gpio_set_drive_capability((gpio_num_t)PIN_MOSI,   GPIO_DRIVE_CAP_1);
  gpio_set_drive_capability((gpio_num_t)PIN_J10_CS, GPIO_DRIVE_CAP_1);
  cfgLoad();
  sensor.enable50Hz(cfg.filt50);

  roomInit();                     // first room reading, up to ~1.1 s, heater off
  pressInit();                    // pressure sensor U6: presence check, stored K

  Serial.println("\nblock_heater -- energy-budget controller");
  Serial.println("heater OFF. 'status' to inspect, 'start' to run.");
  statusCmd();
}

void loop() {
  handleSerial();
  roomService();

  /* State-independent guards */
  if (gate_state && (millis() - t_now_ms) > 5000)
    toFault("no fresh reading while energised");
  if (gate_state && (millis() - gate_on_since) > MAX_GATE_HIGH_MS)
    toFault("gate high beyond guard time");

  switch (state) {
    case PULSE:  servicePulse();  break;
    case SETTLE: serviceSettle(); break;
    case HOLD:   serviceHold();   break;
    case WATCH:    serviceWatch();    break;
    case IDLE:     serviceIdle();     break;
    case PRESTART: servicePrestart(); break;
    case MANUAL:   serviceManual();   break;
    case FAULT:    gateOff();         break;
  }
}
