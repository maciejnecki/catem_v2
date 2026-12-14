// ADS1220 driver for the light detector on the ESP32-C6 shared SPI bus
// (spi_bus.h); port of esp_firmware/main/ads1220.h.
// Configuration per CATEM_SENSOR_DESIGN.md Ch. 15.3.

#pragma once

#include <stdbool.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// Stops conversions so the ADC idles until the next setup.
void ads1220_powerdown(void);

// Resets the ADC and reads the registers back (all 00 after a reset).
void ads1220_reset_readback(uint8_t regs[4]);

// Resets the ADC, writes the configuration and starts conversions.
// regs receives the readback; returns true if it matches the configuration.
bool ads1220_setup(uint8_t regs[4]);

// Reads AIN0 - AIN1. Returns false on DRDY timeout; the data is read anyway.
bool ads1220_read_sample(int32_t* code);

// Switches to the temperature sensor for one conversion, then back to AIN0 - AIN1.
// Takes about four conversion periods.
float ads1220_read_temp(void);

#ifdef __cplusplus
}
#endif
