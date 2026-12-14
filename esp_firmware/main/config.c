// Heater configuration, profiles and the learned model, see config.h.
#include "config.h"

#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "io.h"
#include "nvs.h"

// Specific heat of aluminium, J/(kg*K)
#define CP_ALUMINIUM 897.0f

/* P_SAFETY: the user enters the MEASURED heater power as p_real. The safety
 * bound on k must assume the heater is at least this much stronger than
 * measured, because assumed power above real power is what makes every
 * first pulse undershoot. The factor covers:
 *   supply voltage +5 %  -> power +10 %   (P scales as V squared) [ASSUMPTION]
 *   meter error on V and I, combined    ~3 %                       [ASSUMPTION]
 * Hot cartridges draw slightly LESS than cold, which only adds margin.
 * Compile-time on purpose: a value below 1.0 would invert the guarantee,
 * so it must not be reachable from the serial port. */
#define P_SAFETY 1.15f

// The profile that is active on a board with nothing stored
#define PROFILE_DEFAULT_ID 2

// NVS namespace, keys and the version of the stored records
#define STORE_NAMESPACE  "heater"
#define KEY_SETTINGS     "settings"
#define KEY_PROFILE_ACTIVE "prof_active"
#define RECORD_VERSION   1

/* ---------------- CALIBRATION PROFILES -----------------------------------
 * One line per heater setup. id is what you type after 'profile'. These are
 * the starting values; once a profile has been saved, its stored copy is
 * used. A line with k, R_ba or post_rise 0 has no model yet: the first
 * 'start' with it active is a learning run, and the result is saved into it.
 * 'export' prints the active profile in exactly this format.
 *
 * Series 2026-11: all blocks with the same cartridge pair (6.23 ohm at the
 * MOSFET terminal, changed 2026-11-16) and the same PT1000 (ice-point
 * cal_offset +0.716 K). p_real 92.5 W is the CALCULATED cold value
 * 24^2 / 6.23 ohm and errs high (safe) -- replace it with the measured
 * V (across the cartridges) * I under load. Models are empty: every block
 * relearns, except block #2: its cal_offset, p_real and model are the
 * user's recorded calibration values (preloaded 2026-12-08).
 * rref 4293 ohm: R24 on the control board, measured (2026-11-30). cal_offset
 * +0.716 K was found with the old breakout and must be re-checked on the board.
 *
 * id  name        rref     cal      mass_g  p_real  k     R_ba  post_rise c_total rba_dT0 loss_n
 * ------------------------------------------------------------------------ */
const ProfileDefinition PROFILE_DEFS[] = {
    {1, "block #1", 4293.0f, 0.716f, 68.0f, 92.5f, 0.0f, 0.0f, 0.0f, 0.0f, 0.0f, 1.0f},
    {2, "block #2", 4293.0f, 0.4991244f, 96.75f, 90.0f, 1.4190476f, 16.472542f, 3.1277924f, 127.37174f, 42.8418f, 1.2172252f},
    {3, "block #3", 4293.0f, 0.716f, 81.44f, 92.5f, 0.0f, 0.0f, 0.0f, 0.0f, 0.0f, 1.0f},
    {4, "block #4", 4293.0f, 0.716f, 68.79f, 92.5f, 0.0f, 0.0f, 0.0f, 0.0f, 0.0f, 1.0f},
};
const uint8_t PROFILE_COUNT = sizeof(PROFILE_DEFS) / sizeof(PROFILE_DEFS[0]);

// Defaults; the profile fields are replaced by the active profile at boot.
// rref: control board R24, ERA-3ARB432V, measured 4293 (the old breakout's
// was 4277). p_real: CALCULATED cold value for cartridge pair #2, 24.0^2 /
// 6.28 ohm; errs high (safe) until replaced by the measured V*I under load.
Config config = {
    .rref = 4293.0f,
    .rnom = 1000.0f,
    .cal_offset = 0.0f,
    .mass_g = 96.75f,
    .p_real = 91.7f,
    .setpoint = 65.0f,
    .tol = 0.2f,
    .margin = 0.05f,
    .k = 0.0f,
    .k_mass = 0.0f,
    .k_pwr = 0.0f,
    .k_maxgrow = 1.5f,
    .r_ba = 0.0f,
    .post_rise = 0.0f,
    .c_total = 0.0f,
    .rba_dT0 = 0.0f,
    .loss_n = 1.0f,
    .fast_reserve = 1.0f,
    .fast_enable = true,
    .hold_s = 1800,
    .filt50 = true,
    .log_csv = false,
};

uint8_t profile_index = 0;
const char* model_source = "none";
const char* profile_source = "compiled default";

// Stored form of the shared settings
typedef struct {
    uint16_t version;
    float setpoint, tol, margin, k_maxgrow, fast_reserve, rnom;
    uint32_t hold_s;
    bool fast_enable, filt50, log_csv;
} SettingsRecord;

// Stored form of a profile
typedef struct {
    uint16_t version;
    float rref, cal_offset, mass_g, p_real;
    float k, r_ba, post_rise, c_total, rba_dT0, loss_n;
} ProfileRecord;

/* ---------------- storage -------------------------------------------- */

typedef enum { StoreMissing, StoreOtherVersion, StoreOk } StoreResult;

// Reads a record: missing (or of another size), another version, or read.
static StoreResult store_read_result(const char* key, void* record, size_t size, uint16_t version) {
    nvs_handle_t handle;
    if(nvs_open(STORE_NAMESPACE, NVS_READONLY, &handle) != ESP_OK) return StoreMissing;
    size_t stored = 0;
    StoreResult result = StoreMissing;
    if(nvs_get_blob(handle, key, NULL, &stored) == ESP_OK && stored == size &&
       nvs_get_blob(handle, key, record, &stored) == ESP_OK) {
        uint16_t stored_version;
        memcpy(&stored_version, record, sizeof(stored_version));
        result = stored_version == version ? StoreOk : StoreOtherVersion;
    }
    nvs_close(handle);
    return result;
}

bool store_read(const char* key, void* record, size_t size, uint16_t version) {
    return store_read_result(key, record, size, version) == StoreOk;
}

bool store_write(const char* key, const void* record, size_t size) {
    nvs_handle_t handle;
    if(nvs_open(STORE_NAMESPACE, NVS_READWRITE, &handle) != ESP_OK) return false;
    bool written = nvs_set_blob(handle, key, record, size) == ESP_OK && nvs_commit(handle) == ESP_OK;
    nvs_close(handle);
    return written;
}

// The active profile's id; false if none is stored.
static bool store_read_active_id(uint8_t* id) {
    nvs_handle_t handle;
    if(nvs_open(STORE_NAMESPACE, NVS_READONLY, &handle) != ESP_OK) return false;
    bool found = nvs_get_u8(handle, KEY_PROFILE_ACTIVE, id) == ESP_OK;
    nvs_close(handle);
    return found;
}

static void store_write_active_id(uint8_t id) {
    nvs_handle_t handle;
    if(nvs_open(STORE_NAMESPACE, NVS_READWRITE, &handle) != ESP_OK) return;
    if(nvs_set_u8(handle, KEY_PROFILE_ACTIVE, id) == ESP_OK) nvs_commit(handle);
    nvs_close(handle);
}

/* ---------------- the learned model ---------------------------------- */

float p_safety(void) {
    return P_SAFETY;
}

float p_assumed(void) {
    return config.p_real * P_SAFETY;
}

float k_bound(void) {
    return (config.mass_g / 1000.0f) * CP_ALUMINIUM / p_assumed();
}

bool k_is_learned(void) {
    return config.k > 0.0f && config.k_mass == config.mass_g && config.k_pwr == config.p_real;
}

float k_active(void) {
    return k_is_learned() ? config.k : k_bound();
}

void k_store(float value) {
    config.k = value;
    config.k_mass = config.mass_g;
    config.k_pwr = config.p_real;
}

// The fast model (r_ba, post_rise) belongs to the same plant as k and is
// discarded with it.
void k_invalidate(const char* why) {
    bool had = config.k != 0.0f || config.r_ba != 0.0f || config.post_rise != 0.0f;
    config.k = config.k_mass = config.k_pwr = 0.0f;
    config.r_ba = config.post_rise = 0.0f;
    config.c_total = config.rba_dT0 = 0.0f;
    config.loss_n = 1.0f;
    model_source = "none";
    if(had) out_printf("[K] learned model discarded (%s) -- next run relearns from the bound\n", why);
}

bool fast_ready(void) {
    return k_is_learned() && config.r_ba > 0.0f && config.post_rise > 0.0f;
}

/* Heat-loss law. Loss to the room grows a little faster than (T - T_amb)
 * because natural convection strengthens with temperature difference.
 * Measured on block #2: R_ba 14.2 K/W at 45 K above room, 17.3 K/W at 12 K
 * above room. loss_n = 1 means a constant R_ba; below 2 K the law is held
 * at its 2 K value. */
float rba_at(float delta_kelvin) {
    if(config.r_ba <= 0.0f) return 0.0f;
    if(config.rba_dT0 <= 0.0f || config.loss_n == 1.0f) return config.r_ba;
    if(delta_kelvin < 2.0f) delta_kelvin = 2.0f;
    return config.r_ba * powf(delta_kelvin / config.rba_dT0, 1.0f - config.loss_n);
}

/* ---------------- profiles ------------------------------------------- */

int profile_find(int id) {
    for(uint8_t index = 0; index < PROFILE_COUNT; index++)
        if(PROFILE_DEFS[index].id == id) return index;
    return -1;
}

static void profile_key(uint8_t index, char* key, size_t size) {
    snprintf(key, size, "prof%u", (unsigned)PROFILE_DEFS[index].id);
}

static void profile_from_definition(uint8_t index, ProfileRecord* record) {
    const ProfileDefinition* definition = &PROFILE_DEFS[index];
    record->version = RECORD_VERSION;
    record->rref = definition->rref;
    record->cal_offset = definition->cal_offset;
    record->mass_g = definition->mass_g;
    record->p_real = definition->p_real;
    record->k = definition->k;
    record->r_ba = definition->r_ba;
    record->post_rise = definition->post_rise;
    record->c_total = definition->c_total;
    record->rba_dT0 = definition->rba_dT0;
    record->loss_n = definition->loss_n;
}

// Captures the configuration. k is only taken while it belongs to the
// configured mass and power.
static void profile_from_config(ProfileRecord* record) {
    record->version = RECORD_VERSION;
    record->rref = config.rref;
    record->cal_offset = config.cal_offset;
    record->mass_g = config.mass_g;
    record->p_real = config.p_real;
    record->k = k_is_learned() ? config.k : 0.0f;
    record->r_ba = config.r_ba;
    record->post_rise = config.post_rise;
    record->c_total = config.c_total;
    record->rba_dT0 = config.rba_dT0;
    record->loss_n = config.loss_n;
}

// A stored k belongs to the profile's own mass and power.
static void profile_to_config(const ProfileRecord* record) {
    config.rref = record->rref;
    config.cal_offset = record->cal_offset;
    config.mass_g = record->mass_g;
    config.p_real = record->p_real;
    if(record->k > 0.0f)
        k_store(record->k);
    else
        config.k = config.k_mass = config.k_pwr = 0.0f;
    config.r_ba = record->r_ba;
    config.post_rise = record->post_rise;
    config.c_total = record->c_total;
    config.rba_dT0 = record->rba_dT0;
    config.loss_n = record->loss_n;
}

static bool profile_load(uint8_t index, ProfileRecord* record) {
    char key[12];
    profile_key(index, key, sizeof(key));
    return store_read(key, record, sizeof(*record), RECORD_VERSION);
}

static void profile_save(uint8_t index, const ProfileRecord* record) {
    char key[12];
    profile_key(index, key, sizeof(key));
    store_write(key, record, sizeof(*record));
}

static void profile_print_model(const char* tag, const ProfileRecord* record) {
    if(record->k > 0.0f && record->r_ba > 0.0f && record->post_rise > 0.0f)
        out_printf("%s mass %.2f g  p_real %.1f W  k %.3f s/K  R_ba %.2f K/W  post_rise %.3f K"
                   "  C_total %.1f J/K  loss_n %.3f\n",
                   tag, record->mass_g, record->p_real, record->k, record->r_ba, record->post_rise,
                   record->c_total, record->loss_n);
    else
        out_printf("%s mass %.2f g  p_real %.1f W  no model yet -> 'start' runs a learning run\n", tag,
                   record->mass_g, record->p_real);
}

void profile_activate(uint8_t index, const char* why) {
    ProfileRecord record;
    if(profile_load(index, &record)) {
        profile_source = "stored in NVS";
    } else {
        profile_from_definition(index, &record);
        profile_source = "compiled default";
    }
    profile_to_config(&record);
    profile_index = index;
    model_source = fast_ready() ? profile_source : "none";
    store_write_active_id(PROFILE_DEFS[index].id);
    out_printf("[PROFILE] %s: #%u %s active (%s)\n", why, (unsigned)PROFILE_DEFS[index].id,
               PROFILE_DEFS[index].name, profile_source);
    profile_print_model("[PROFILE]  ", &record);
    if(k_is_learned() && config.k < k_bound())
        out_printf("[PROFILE] warning: k %.3f s/K is below the safety bound %.3f s/K for this mass\n"
                   "          and power -- check that this profile belongs to the attached block.\n",
                   config.k, k_bound());
}

void profile_restore_default(void) {
    ProfileRecord record;
    profile_from_definition(profile_index, &record);
    profile_to_config(&record);
    model_source = fast_ready() ? "compiled default" : "none";
    config_save();
    out_printf("[PROFILE] #%u %s reset to its PROFILE_DEFS line\n", (unsigned)PROFILE_DEFS[profile_index].id,
               PROFILE_DEFS[profile_index].name);
}

void profile_list(void) {
    out_printf("[PROFILE] id  name        source            model\n");
    for(uint8_t index = 0; index < PROFILE_COUNT; index++) {
        ProfileRecord record;
        bool stored = profile_load(index, &record);
        if(!stored) profile_from_definition(index, &record);
        char tag[64];
        snprintf(tag, sizeof(tag), "[PROFILE] %c%2u %-11s %-17s", index == profile_index ? '*' : ' ',
                 (unsigned)PROFILE_DEFS[index].id, PROFILE_DEFS[index].name, stored ? "NVS" : "compiled");
        profile_print_model(tag, &record);
    }
    out_printf("[PROFILE] 'profile <id>' to switch; unsaved 'set' changes are discarded\n");
}

/* Prints a float as a C literal that reads back bit-exact: the shortest of
 * 6..9 significant digits that round-trips, with a decimal point or
 * exponent and an 'f' suffix. */
static void format_c_float(char* text, size_t size, float value) {
    for(int precision = 6; precision <= 9; precision++) {
        snprintf(text, size, "%.*g", precision, (double)value);
        if(strtof(text, NULL) == value) break;
    }
    if(!strchr(text, '.') && !strchr(text, 'e') && !strchr(text, 'n') && !strchr(text, 'i'))
        strncat(text, ".0", size - strlen(text) - 1);
    strncat(text, "f", size - strlen(text) - 1);
}

void profile_export(void) {
    if(!fast_ready())
        out_printf("[EXPORT] note: this profile has no complete model yet (k, R_ba or post_rise\n"
                   "         missing); the line below would start with a learning run.\n");
    ProfileRecord record;
    profile_from_config(&record);
    const float values[10] = {record.rref, record.cal_offset, record.mass_g, record.p_real, record.k,
                              record.r_ba, record.post_rise, record.c_total, record.rba_dT0, record.loss_n};
    char line[256];
    int position = snprintf(line, sizeof(line), "  { %2u, \"%s\"", (unsigned)PROFILE_DEFS[profile_index].id,
                            PROFILE_DEFS[profile_index].name);
    for(uint8_t index = 0; index < 10; index++) {
        char number[24];
        format_c_float(number, sizeof(number), values[index]);
        position += snprintf(line + position, sizeof(line) - position, ", %s", number);
    }
    snprintf(line + position, sizeof(line) - position, " },");
    out_printf("[EXPORT] replace this profile's line in PROFILE_DEFS with:\n");
    out_printf("%s\n", line);
    out_printf("[EXPORT] end\n");
}

/* ---------------- settings ------------------------------------------- */

void config_save(void) {
    SettingsRecord settings = {
        .version = RECORD_VERSION,
        .setpoint = config.setpoint,
        .tol = config.tol,
        .margin = config.margin,
        .k_maxgrow = config.k_maxgrow,
        .fast_reserve = config.fast_reserve,
        .rnom = config.rnom,
        .hold_s = config.hold_s,
        .fast_enable = config.fast_enable,
        .filt50 = config.filt50,
        .log_csv = config.log_csv,
    };
    store_write(KEY_SETTINGS, &settings, sizeof(settings));
    ProfileRecord record;
    profile_from_config(&record);
    profile_save(profile_index, &record);
    profile_source = "stored in NVS";
    out_printf("[NVS] saved (profile #%u %s)\n", (unsigned)PROFILE_DEFS[profile_index].id,
               PROFILE_DEFS[profile_index].name);
}

// The stored active profile, else PROFILE_DEFAULT_ID, else the first.
static void profile_boot(void) {
    uint8_t id = PROFILE_DEFAULT_ID;
    store_read_active_id(&id);
    int index = profile_find(id);
    if(index < 0) index = profile_find(PROFILE_DEFAULT_ID);
    if(index < 0) index = 0;
    profile_activate((uint8_t)index, "boot");
}

void config_load(void) {
    SettingsRecord settings;
    StoreResult result = store_read_result(KEY_SETTINGS, &settings, sizeof(settings), RECORD_VERSION);
    if(result == StoreOk) {
        config.setpoint = settings.setpoint;
        config.tol = settings.tol;
        config.margin = settings.margin;
        config.k_maxgrow = settings.k_maxgrow;
        config.fast_reserve = settings.fast_reserve;
        config.rnom = settings.rnom;
        config.hold_s = settings.hold_s;
        config.fast_enable = settings.fast_enable;
        config.filt50 = settings.filt50;
        config.log_csv = settings.log_csv;
        out_printf("[NVS] config loaded\n");
    } else if(result == StoreOtherVersion) {
        out_printf("[NVS] stored config is an older version, ignored\n");
        out_printf("[NVS] no stored config, using defaults\n");
    } else {
        out_printf("[NVS] no stored config, using defaults\n");
    }
    profile_boot();
}
