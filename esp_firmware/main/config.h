// Heater configuration, calibration profiles and the learned model.
//
// CONFIGURATION
//   p_real is the MEASURED heater power at the supply voltage in use. The
//   firmware adds its own safety factor (P_SAFETY) wherever safety depends on
//   it, and uses p_real unmodified wherever it computes a physical quantity
//   (P_loss, C_eff). Enter what you measured; do not pad it.
//   k_mass and k_pwr record the plant the k in use was learned against. k is
//   a property of the hardware, not of the setpoint, so a setpoint change
//   keeps it. A change to mass_g or p_real does not: those define the safety
//   bound itself.
//
// CALIBRATION PROFILES
//   One profile per heater setup (block + cartridges + vial). A profile holds
//   rref, cal_offset, mass_g, p_real and the learned model (k, R_ba,
//   post_rise, c_total, rba_dT0, loss_n). Setpoint, hold_s, fast_reserve, log
//   mode etc. are shared by all profiles.
//   'profile'         lists the profiles, '*' marks the active one
//   'profile <id>'    activates one (e.g. 'profile 3'), only while idle
//   'profile default' puts the compiled values of the active profile back
//   'export'          prints the active profile as a PROFILE_DEFS line
//   The active profile is remembered across reboots. Everything the firmware
//   learns or saves goes into the profile that was active when the run
//   started. Each profile starts from its line in PROFILE_DEFS; once it has
//   been saved, the stored copy is used instead. A new setup: add a line with
//   k, R_ba and post_rise 0, activate it, 'start' -> learning run.
//   A profile is only valid for the hardware it was learned on. Rewiring the
//   ESP does not change it; a mechanical or electrical change on the heater
//   side does ('reset', then a learning run).
//
// STORAGE (NVS namespace "heater"): "settings" the shared settings,
// "prof<id>" each saved profile, "prof_active" the active profile's id.
// Every record starts with a version and is ignored when it does not match.

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

// Runtime configuration: the shared settings and the active profile's values.
// Units: rref, rnom ohm; cal_offset K (added to the computed temperature);
// mass_g g (BARE block only, erring low is safe); p_real W; setpoint degC;
// tol K (reported tolerance); margin (fraction of each pulse held back);
// k s/K (0 = not learned, the bound is used); k_mass g and k_pwr W (the plant
// k belongs to); k_maxgrow (cap on the per-pulse growth of k); r_ba K/W
// (learned block-to-ambient resistance); post_rise K (learned rise of the
// reading after a pulse is cut); c_total J/K (total heat capacity, 0 =
// unknown); rba_dT0 K (T_set - T_amb at which r_ba was measured); loss_n
// (loss ~ (T - T_amb)^loss_n); fast_reserve K (the fast pulse aims for a peak
// this far below setpoint); fast_enable (false forces the learning sequence);
// hold_s s (0 = hold until stopped); filt50 (50 Hz mains notch); log_csv
// (csv for the serial plotter, else aligned text).
typedef struct {
    float rref, rnom, cal_offset, mass_g, p_real;
    float setpoint, tol, margin;
    float k, k_mass, k_pwr, k_maxgrow;
    float r_ba, post_rise, c_total, rba_dT0, loss_n;
    float fast_reserve;
    bool fast_enable;
    uint32_t hold_s;
    bool filt50, log_csv;
} Config;

extern Config config;

// One compiled profile line. Units as in Config.
typedef struct {
    uint8_t id;
    const char* name;
    float rref, cal_offset, mass_g, p_real;
    float k, r_ba, post_rise, c_total, rba_dT0, loss_n;
} ProfileDefinition;

extern const ProfileDefinition PROFILE_DEFS[];
extern const uint8_t PROFILE_COUNT;

// Index of the active profile in PROFILE_DEFS
extern uint8_t profile_index;

// Where the model in use came from, for 'status'
extern const char* model_source;

// Where the active profile came from: "stored in NVS" or "compiled default"
extern const char* profile_source;

/* ---------------- the learned model ---------------------------------- */

// The heater power the safety bound assumes: p_real * P_SAFETY, W.
float p_assumed(void);
float p_safety(void);

// k_min = (m * c_p) / (P_real * P_SAFETY), s/K: bare block and inflated
// power both make the bound smaller than the truth, so the first pulse
// undershoots.
float k_bound(void);

// True if k was learned on the configured mass and power.
bool k_is_learned(void);

// The learned k, else the bound.
float k_active(void);

// Stores k with the current mass and power as its plant.
void k_store(float value);

// Discards the whole learned model (k, R_ba, post_rise, C_total, loss law).
void k_invalidate(const char* why);

// True when the fast heat-up model (k, R_ba, post_rise) is complete.
bool fast_ready(void);

// Block-to-ambient resistance at dT above the room, K/W:
//     R_ba(dT) = r_ba * (dT / rba_dT0)^(1 - loss_n)
float rba_at(float delta_kelvin);

/* ---------------- profiles and storage ------------------------------- */

// Index of the profile with this id, or -1.
int profile_find(int id);

// Makes profile index the active one: its stored copy if there is one, else
// its compiled line. Unsaved changes are discarded.
void profile_activate(uint8_t index, const char* why);

// Puts the active profile's compiled line back and saves it.
void profile_restore_default(void);

// 'profile': all profiles with their source and model.
void profile_list(void);

// 'export': the active profile as a PROFILE_DEFS line (exact values).
void profile_export(void);

// 'save': the shared settings and the active profile.
void config_save(void);

// 'load' and boot: the shared settings, then the stored active profile.
void config_load(void);

// Reads a stored record of exactly size bytes whose first two bytes are
// its version; false if missing, of another size or another version.
bool store_read(const char* key, void* record, size_t size, uint16_t version);

// Writes a record; false on a storage error.
bool store_write(const char* key, const void* record, size_t size);
