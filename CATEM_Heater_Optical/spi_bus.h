// Shared SPI bus of the ESP32-C6 mainboard (SPI2, mode 1, 250 kHz): the
// light detector's ADS1220 and the mainboard's MAX31865. Each chip listens
// only while its own chip select is low. Both chip selects are driven by
// hand. Port of esp_firmware/main/spi_bus.h with a bus mutex: the heater
// (loop task, MAX31865) and the optical task (ADS1220) use the bus at the
// same time, so every select ... transfer ... deselect sequence runs between
// spi_bus_lock() and spi_bus_unlock().
//
// Pin map (ESP32-C6 DevKit on control board rev 2.8):
//   IO23  MISO   light detector D_out (and MAX31865 SDO)
//   IO22  MOSI   light detector D_in  (and MAX31865 SDI)
//   IO21  SCLK   light detector SCLK  (and MAX31865 SCLK)
//   IO6   CS     light detector (ADS1220, J10)
//   IO20  CS     MAX31865

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define SPI_PIN_MISO         23
#define SPI_PIN_MOSI         22
#define SPI_PIN_SCLK         21
#define SPI_PIN_CS_ADS1220   6
#define SPI_PIN_CS_MAX31865  20

// Drives both chip selects high, then starts the bus. Safe to call twice.
void spi_bus_init(void);

// The bus mutex. Held only for one register access or one data read.
void spi_bus_lock(void);
void spi_bus_unlock(void);

// Chip select low or high, with the settling delays around it. Only while
// the bus is locked.
void spi_bus_select(int cs_pin);
void spi_bus_deselect(int cs_pin);

// Clocks out length bytes of tx to the selected chip; rx (or NULL) receives
// the bytes read at the same time. At most 64 bytes. Only while locked.
void spi_bus_transfer(const uint8_t* tx, uint8_t* rx, size_t length);

// The MISO level, for the ADS1220's data-ready signal on DOUT/DRDY.
bool spi_bus_miso_low(void);

#ifdef __cplusplus
}
#endif
