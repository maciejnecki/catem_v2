// ADS1220 driver for the Pico 2 SPI0. Same API and register logic as
// apps/catem_flipper/ads1220 (port of tests/pico_test/main.c).
// Configuration per CATEM_SENSOR_DESIGN.md Ch. 15.3.
//
// Wiring (Bring-up Ch. 4.1), J1 pin -> Pico 2 pin:
//   1 GND       -> 38 GND
//   2 +5V_IN    -> 40 VBUS
//   3 3V3 (VIO) -> 36 3V3(OUT)
//   4 GND       -> 23 GND
//   5 CS        -> 22 GP17
//   6 SCLK      -> 24 GP18 (SPI0 SCK)
//   7 DIN       -> 25 GP19 (SPI0 TX)
//   8 DOUT/DRDY -> 21 GP16 (SPI0 RX)

#pragma once

#include <stdbool.h>
#include <stdint.h>

extern const uint8_t ads1220_expected_regs[4];

void ads1220_init(void);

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
