// MAX31865 on the shared hardware SPI bus (spi_bus.h), in place of
// Adafruit_MAX31865 on software SPI. Same calls, same register sequence and
// same one-shot timing as Adafruit_MAX31865 1.6 (bias on, 10 ms, 1-shot,
// 65 ms, read, bias off; readFault() with its default automatic fault
// detection cycle, which leaves the bias on), so the heater's readings and
// self-heating are unchanged. The bus is locked only for each register
// access, never across the delays, so the ADS1220 keeps its 20 SPS.

#pragma once

#include <stdint.h>

typedef enum { MAX31865_2WIRE = 0, MAX31865_3WIRE = 1, MAX31865_4WIRE = 0 } max31865_numwires_t;

class Max31865Bus {
public:
    explicit Max31865Bus(int cs_pin) : cs(cs_pin) {}

    // The bus (spi_bus_init) must be started first.
    bool begin(max31865_numwires_t wires);

    // One-shot conversion; the 15-bit ratio to the reference (fault bit removed).
    uint16_t readRTD(void);

    // Runs the automatic fault detection cycle, then returns the fault status.
    uint8_t readFault(void);

    void clearFault(void);
    void enable50Hz(bool on);

private:
    int cs;
    uint8_t readRegister8(uint8_t address);
    uint16_t readRegister16(uint8_t address);
    void readRegisterN(uint8_t address, uint8_t* buffer, uint8_t count);
    void writeRegister8(uint8_t address, uint8_t value);
    void setWires(max31865_numwires_t wires);
    void enableBias(bool on);
    void autoConvert(bool on);
    void setThresholds(uint16_t lower, uint16_t upper);
};
