// MAX31865 driver, see max31865.h. Each function follows Adafruit_MAX31865.cpp
// (library 1.6) step for step.
#include "max31865.h"

#include "spi_bus.h"
#include "timebase.h"

#define CS_PIN SPI_PIN_CS_MAX31865

#define REG_CONFIG    0x00
#define REG_RTD_MSB   0x01
#define REG_HFAULT_MSB 0x03
#define REG_HFAULT_LSB 0x04
#define REG_LFAULT_MSB 0x05
#define REG_LFAULT_LSB 0x06
#define REG_FAULT_STATUS 0x07
#define WRITE_BIT     0x80

#define CONFIG_BIAS         0x80
#define CONFIG_MODE_AUTO    0x40
#define CONFIG_ONE_SHOT     0x20
#define CONFIG_3WIRE        0x10
#define CONFIG_FAULT_CLEAR  0x02
#define CONFIG_FILTER_50HZ  0x01

// Bias on, automatic fault detection (Adafruit MAX31865_FAULT_AUTO)
#define CONFIG_FAULT_AUTO 0x84

// Keeps the wire-count and filter bits when the fault cycle is started
#define CONFIG_KEEP_WIRES_FILTER 0x11

// Fault-cycle and one-shot bits, cleared together with a fault clear
#define CONFIG_CYCLE_BITS 0x2C

// Reads count (at most 3) registers from address on. The bus is locked for
// this access only.
static void read_registers(uint8_t address, uint8_t* values, uint8_t count) {
    uint8_t transmit[4] = {(uint8_t)(address & 0x7F), 0, 0, 0}, receive[4] = {0, 0, 0, 0};
    if(count > 3) count = 3;
    spi_bus_lock();
    spi_bus_select(CS_PIN);
    spi_bus_transfer(transmit, receive, (size_t)count + 1);
    spi_bus_deselect(CS_PIN);
    spi_bus_unlock();
    for(uint8_t index = 0; index < count; index++)
        values[index] = receive[index + 1];
}

static uint8_t read_register8(uint8_t address) {
    uint8_t value = 0;
    read_registers(address, &value, 1);
    return value;
}

static uint16_t read_register16(uint8_t address) {
    uint8_t values[2] = {0, 0};
    read_registers(address, values, 2);
    return (uint16_t)((values[0] << 8) | values[1]);
}

// Writes one register. The bus is locked for this access only.
static void write_register8(uint8_t address, uint8_t value) {
    uint8_t transmit[2] = {(uint8_t)(address | WRITE_BIT), value};
    spi_bus_lock();
    spi_bus_select(CS_PIN);
    spi_bus_transfer(transmit, NULL, 2);
    spi_bus_deselect(CS_PIN);
    spi_bus_unlock();
}

// Sets or clears bits in the configuration register.
static void config_bits(uint8_t bits, bool on) {
    uint8_t value = read_register8(REG_CONFIG);
    if(on)
        value |= bits;
    else
        value &= (uint8_t)~bits;
    write_register8(REG_CONFIG, value);
}

void max31865_clear_fault(void) {
    uint8_t value = read_register8(REG_CONFIG);
    value &= (uint8_t)~CONFIG_CYCLE_BITS;
    value |= CONFIG_FAULT_CLEAR;
    write_register8(REG_CONFIG, value);
}

// 2-wire is the 3-wire bit cleared; fault thresholds 0 and FFFF never trip.
void max31865_begin(void) {
    config_bits(CONFIG_3WIRE, false);
    config_bits(CONFIG_BIAS, false);
    config_bits(CONFIG_MODE_AUTO, false);
    write_register8(REG_LFAULT_LSB, 0x00);
    write_register8(REG_LFAULT_MSB, 0x00);
    write_register8(REG_HFAULT_LSB, 0xFF);
    write_register8(REG_HFAULT_MSB, 0xFF);
    max31865_clear_fault();
}

uint16_t max31865_read_rtd(void) {
    max31865_clear_fault();
    config_bits(CONFIG_BIAS, true);
    delay_ms(10);
    config_bits(CONFIG_ONE_SHOT, true);
    delay_ms(65);

    uint16_t rtd = read_register16(REG_RTD_MSB);

    config_bits(CONFIG_BIAS, false);

    // The lowest bit is the fault flag
    return rtd >> 1;
}

uint8_t max31865_read_fault(void) {
    uint8_t value = read_register8(REG_CONFIG) & CONFIG_KEEP_WIRES_FILTER;
    write_register8(REG_CONFIG, (uint8_t)(value | CONFIG_FAULT_AUTO));
    delay_ms(1);
    return read_register8(REG_FAULT_STATUS);
}

void max31865_enable_50hz(bool on) {
    config_bits(CONFIG_FILTER_50HZ, on);
}
