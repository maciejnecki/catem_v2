// Room sensor, see room.h.
//
// TMP117 registers (TI datasheet SNOSD82): 0x00 temperature, signed 16 bit,
// 1 LSB = 7.8125 mK; 0x01 configuration; 0x0F device ID (bits 11..0 =
// 0x117). Configuration written at boot: 0x0220 = continuous conversion,
// CONV 100 (1 s cycle), AVG 01 (8 averages, ~125 ms active per second), so
// the chip warms itself by far less than its 0.1 K accuracy. Until its first
// conversion the result register holds 0x8000 (-256 degC), which the
// plausibility window rejects.
#include "room.h"

#include <math.h>
#include <stdio.h>

#include "i2c_bus.h"
#include "io.h"
#include "timebase.h"

#define TMP117_ADDRESS 0x48
#define REG_TEMPERATURE 0x00
#define REG_CONFIG      0x01
#define REG_DEVICE_ID   0x0F
#define TMP117_CONFIG   0x0220
#define TMP117_ID       0x0117
#define ID_MASK         0x0FFF

// Kelvin per count
#define KELVIN_PER_COUNT 0.0078125f

// One reading every PERIOD_MS; a reading older than MAX_AGE_MS is not used
#define PERIOD_MS  5000
#define MAX_AGE_MS 30000

// Smoothing time constant, s
#define FILTER_S 20.0f

// Plausibility window, degC; also rejects the power-on value
#define MIN_C (-20.0f)
#define MAX_C 60.0f

// Boot: how long to wait for the first conversion, and the poll step, ms
#define FIRST_WAIT_MS 1100
#define FIRST_POLL_MS 50

static bool found;
static float filtered = NAN, raw = NAN;
static uint32_t valid_ms, request_ms;
static bool was_valid, lost_announced;
static char error[40];

bool room_valid(void) {
    return !isnan(filtered) && (now_ms() - valid_ms) < MAX_AGE_MS;
}

float room_temperature(void) {
    return filtered;
}

float room_raw(void) {
    return raw;
}

uint32_t room_age_ms(void) {
    return now_ms() - valid_ms;
}

const char* room_error(void) {
    return error;
}

static void fail(const char* why) {
    snprintf(error, sizeof(error), "%s", why);
}

// Register pointer write + 2-byte read, MSB first.
static bool read16(uint8_t reg, uint16_t* value) {
    uint8_t bytes[2];
    if(!i2c_bus_read_register(TMP117_ADDRESS, reg, bytes, 2)) return false;
    *value = (uint16_t)((bytes[0] << 8) | bytes[1]);
    return true;
}

static bool write16(uint8_t reg, uint16_t value) {
    uint8_t bytes[3] = {reg, (uint8_t)(value >> 8), (uint8_t)(value & 0xFF)};
    return i2c_bus_write(TMP117_ADDRESS, bytes, sizeof(bytes));
}

// Checks one reading and feeds it into the filtered value; the first
// reading, or the first after a gap, is taken as it is.
static bool accept(float temperature, uint32_t now, bool valid) {
    if(temperature < MIN_C || temperature > MAX_C) {
        fail("implausible value");
        return false;
    }
    float seconds = (now - valid_ms) / 1000.0f;
    if(isnan(filtered) || !valid)
        filtered = temperature;
    else
        filtered += (temperature - filtered) * (seconds / (FILTER_S + seconds));
    raw = temperature;
    valid_ms = now;
    error[0] = 0;
    return true;
}

static bool fetch(void) {
    uint32_t now = now_ms();
    bool valid = room_valid();
    if(!found) {
        fail("TMP117 not found at boot");
        return false;
    }
    uint16_t value;
    if(!read16(REG_TEMPERATURE, &value)) {
        fail("I2C: no answer");
        return false;
    }
    return accept((int16_t)value * KELVIN_PER_COUNT, now, valid);
}

void room_begin(void) {
    i2c_bus_begin();
    uint16_t id = 0;
    if(!read16(REG_DEVICE_ID, &id)) {
        fail("no ACK at 0x48 -- check wiring/ADD0");
        return;
    }
    if((id & ID_MASK) != TMP117_ID) {
        char text[40];
        snprintf(text, sizeof(text), "wrong device ID 0x%04X", id);
        fail(text);
        return;
    }
    found = true;

    // A failed write leaves the identical default configuration
    write16(REG_CONFIG, TMP117_CONFIG);

    // First conversion: ~125 ms
    uint32_t start = now_ms();
    while(now_ms() - start < FIRST_WAIT_MS) {
        delay_ms(FIRST_POLL_MS);
        if(fetch()) break;
    }
    request_ms = now_ms();
    was_valid = room_valid();
}

bool room_service(bool skip_read, bool run_keeps_value) {
    uint32_t now = now_ms();
    bool valid = room_valid();
    if(valid != was_valid) {
        if(!valid)
            out_printf("[ROOM] no valid room reading for %u s (%s) -- drift estimate used%s\n",
                       (unsigned)(MAX_AGE_MS / 1000), error[0] ? error : "no sensor",
                       run_keeps_value ? "; this run keeps the last value" : "");
        else if(lost_announced)
            out_printf("[ROOM] room sensor reading valid again\n");
        lost_announced = !valid;
        was_valid = valid;
    }
    if(skip_read) return false;
    if(now - request_ms < PERIOD_MS) return false;
    request_ms = now;
    return fetch();
}
