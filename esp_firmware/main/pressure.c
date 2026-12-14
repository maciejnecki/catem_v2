// Pressure sensor and I2C scan, see pressure.h.
#include "pressure.h"

#include <math.h>
#include <stdint.h>

#include "board.h"
#include "config.h"
#include "driver/gpio.h"
#include "i2c_bus.h"
#include "io.h"
#include "timebase.h"

#define ADDRESS_OLD 0x6D
#define ADDRESS_NEW 0x58

// Range defaults for -100..0 kPa: K (old chip) and span in Pa (new chip)
#define K_DEFAULT    64.0f
#define SPAN_DEFAULT 100000.0f

// 2^21: full scale of the new chip's pressure count
#define NEW_FULL_SCALE 2097152.0f

// New chip: measurement time (datasheet example: 20 ms); old chip: poll
// step and limit for the conversion, ms
#define NEW_WAIT_MS   25
#define OLD_POLL_MS   5
#define OLD_LIMIT_MS  100

// TMP117 addresses (ADD0 to GND, VCC, SDA, SCL), for the scan's labels
#define TMP117_FIRST 0x48
#define TMP117_LAST  0x4B

#define KEY_PRESSURE   "pressure"
#define RECORD_VERSION 1

// Stored form of the range settings
typedef struct {
    uint16_t version;
    float k, span;
} PressureRecord;

static float range_k = K_DEFAULT;
static float range_span = SPAN_DEFAULT;

// 0 = not found, else ADDRESS_OLD or ADDRESS_NEW
static uint8_t chip_address;

// New chip: temperature offset (counts) and shift
static float temperature_offset;
static int temperature_shift;

static bool read8(uint8_t address, uint8_t reg, uint8_t* value) {
    return i2c_bus_read_register(address, reg, value, 1);
}

static bool write8(uint8_t address, uint8_t reg, uint8_t value) {
    uint8_t bytes[2] = {reg, value};
    return i2c_bus_write(address, bytes, sizeof(bytes));
}

// Finds the sensor and, for the new chip, reads its temperature calibration.
static bool detect(void) {
    chip_address = 0;
    if(i2c_bus_probe(ADDRESS_OLD)) {
        chip_address = ADDRESS_OLD;
        return true;
    }
    if(!i2c_bus_probe(ADDRESS_NEW)) return false;
    uint8_t id = 0, calibration_20 = 0, calibration_21 = 0;
    if(!read8(ADDRESS_NEW, 0x00, &id) || !read8(ADDRESS_NEW, 0x20, &calibration_20) ||
       !read8(ADDRESS_NEW, 0x21, &calibration_21))
        return false;
    if(id != ADDRESS_NEW) out_printf("[PRESS] note: ID register reads 0x%02X (expected 0x58)\n", id);
    float offset = ldexpf(1.0f, calibration_20 & 0x7F);
    temperature_offset = (calibration_20 & 0x80) ? -offset : offset;
    temperature_shift = calibration_21 / 10;
    chip_address = ADDRESS_NEW;
    return true;
}

// One measurement: the signed 24-bit pressure count, and pressure and
// temperature converted. false with the reason on any bus error or timeout.
static bool measure(int32_t* raw_pressure, float* pressure_pa, float* temperature_c, const char** error) {
    if(chip_address == 0 && !detect()) {
        *error = "no answer at 0x6D or 0x58";
        return false;
    }
    uint8_t bytes[5];
    if(chip_address == ADDRESS_NEW) {
        if(!write8(chip_address, 0x01, 0x01)) {
            chip_address = 0;
            *error = "no answer at 0x58";
            return false;
        }
        delay_ms(NEW_WAIT_MS);

        // Single-register reads only
        for(uint8_t index = 0; index < 5; index++)
            if(!read8(chip_address, 0x04 + index, &bytes[index])) {
                *error = "read error (data)";
                return false;
            }
    } else {
        if(!write8(chip_address, 0x30, 0x0A)) {
            chip_address = 0;
            *error = "no answer at 0x6D";
            return false;
        }
        uint32_t start = now_ms();
        uint8_t command = 0x08;
        do {
            delay_ms(OLD_POLL_MS);
            if(!read8(chip_address, 0x30, &command)) {
                *error = "read error (status)";
                return false;
            }
        } while((command & 0x08) && now_ms() - start < OLD_LIMIT_MS);
        if(command & 0x08) {
            *error = "conversion did not finish within 100 ms";
            return false;
        }
        for(uint8_t index = 0; index < 5; index++)
            if(!read8(chip_address, 0x06 + index, &bytes[index])) {
                *error = "read error (data)";
                return false;
            }
    }

    // 24-bit two's complement pressure, 16-bit signed temperature
    int32_t pressure = ((int32_t)bytes[0] << 16) | ((int32_t)bytes[1] << 8) | bytes[2];
    if(pressure & 0x800000) pressure -= 0x1000000;
    int16_t temperature = (int16_t)(((uint16_t)bytes[3] << 8) | bytes[4]);
    *raw_pressure = pressure;
    if(chip_address == ADDRESS_NEW) {
        *pressure_pa = pressure / NEW_FULL_SCALE * range_span;
        *temperature_c = ldexpf((float)temperature - temperature_offset, -temperature_shift) + 25.0f;
    } else {
        *pressure_pa = range_k > 0.0f ? pressure / range_k : NAN;
        *temperature_c = temperature / 256.0f;
    }
    return true;
}

static void save_settings(void) {
    PressureRecord record = {.version = RECORD_VERSION, .k = range_k, .span = range_span};
    store_write(KEY_PRESSURE, &record, sizeof(record));
}

void pressure_begin(void) {
    i2c_bus_begin();
    PressureRecord record;
    if(store_read(KEY_PRESSURE, &record, sizeof(record), RECORD_VERSION)) {
        range_k = record.k;
        range_span = record.span;
    }
    if(!detect()) out_printf("[PRESS] XGZP6847D: no answer at 0x6D or 0x58 -- 'i2cscan' to check the bus\n");
}

const char* pressure_chip_name(void) {
    return chip_address == ADDRESS_NEW   ? "new chip (C series) at 0x58"
           : chip_address == ADDRESS_OLD ? "old chip at 0x6D"
                                         : "not found";
}

float pressure_k(void) {
    return range_k;
}

float pressure_span(void) {
    return range_span;
}

bool pressure_set_k(float value) {
    if(value < 0.0f) {
        out_printf("[CMD] press_k must be >= 0 (0 = raw counts)\n");
        return false;
    }
    range_k = value;
    save_settings();
    return true;
}

bool pressure_set_span(float value) {
    if(value <= 0.0f) {
        out_printf("[CMD] press_span must be > 0 Pa (PMAX - PMIN)\n");
        return false;
    }
    range_span = value;
    save_settings();
    return true;
}

void pressure_print(void) {
    int32_t raw;
    float pressure, temperature;
    const char* error = "";
    if(!measure(&raw, &pressure, &temperature, &error)) {
        out_printf("P = --   (XGZP6847D: %s)\n", error);
        return;
    }
    if(isnan(pressure))
        out_printf("P raw = %ld counts  (K not set: 'set press_k <K>')   sensor T = %.2f degC\n", (long)raw,
                   temperature);
    else
        out_printf("P = %.3f kPa  (%.1f Pa, raw %ld)   sensor T = %.2f degC\n", pressure / 1000.0f, pressure,
                   (long)raw, temperature);
}

void pressure_i2c_scan(void) {
    // Bus released, both lines read as plain inputs with only the board
    // pull-ups
    i2c_bus_end();
    gpio_config_t inputs = {
        .pin_bit_mask = (1ULL << PIN_I2C_SDA) | (1ULL << PIN_I2C_SCL),
        .mode = GPIO_MODE_INPUT,
        .pull_up_en = GPIO_PULLUP_DISABLE,
        .pull_down_en = GPIO_PULLDOWN_DISABLE,
        .intr_type = GPIO_INTR_DISABLE,
    };
    gpio_config(&inputs);
    delay_ms(2);
    int sda = gpio_get_level(PIN_I2C_SDA), scl = gpio_get_level(PIN_I2C_SCL);
    out_printf("[I2C] idle level  SDA (IO%d) %s   SCL (IO%d) %s\n", PIN_I2C_SDA,
               sda ? "high, ok" : "LOW -- shorted, held low, or pull-up R27 missing", PIN_I2C_SCL,
               scl ? "high, ok" : "LOW -- shorted, held low, or pull-up R28 missing");

    // Every address that acknowledges
    i2c_bus_begin();
    uint8_t answered = 0;
    for(uint8_t address = 1; address < 127; address++) {
        if(!i2c_bus_probe(address)) continue;
        answered++;
        const char* who = address == ADDRESS_OLD   ? "XGZP6847D pressure sensor U6 (old chip)"
                          : address == ADDRESS_NEW ? "XGZP6847D pressure sensor U6 (new chip, C series)"
                          : (address >= TMP117_FIRST && address <= TMP117_LAST) ? "TMP117 (J11)"
                                                                               : "unknown device";
        out_printf("[I2C] 0x%02X  %s\n", address, who);
    }
    if(answered == 0) out_printf("[I2C] no device answered\n");
    detect();
}
