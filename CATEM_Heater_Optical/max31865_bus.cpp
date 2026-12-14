// MAX31865 on the shared SPI bus, see max31865_bus.h. Each method follows
// Adafruit_MAX31865.cpp (library 1.6) step for step.
#include "max31865_bus.h"

#include <Arduino.h>

#include "spi_bus.h"

#define REG_CONFIG       0x00
#define REG_RTDMSB       0x01
#define REG_HFAULTMSB    0x03
#define REG_HFAULTLSB    0x04
#define REG_LFAULTMSB    0x05
#define REG_LFAULTLSB    0x06
#define REG_FAULTSTAT    0x07

#define CONFIG_BIAS      0x80
#define CONFIG_MODEAUTO  0x40
#define CONFIG_1SHOT     0x20
#define CONFIG_3WIRE     0x10
#define CONFIG_FAULTSTAT 0x02
#define CONFIG_FILT50HZ  0x01

// Bias on, automatic fault detection (Adafruit MAX31865_FAULT_AUTO)
#define CONFIG_FAULT_AUTO 0x84

bool Max31865Bus::begin(max31865_numwires_t wires) {
    setWires(wires);
    enableBias(false);
    autoConvert(false);
    setThresholds(0, 0xFFFF);
    clearFault();
    return true;
}

uint16_t Max31865Bus::readRTD(void) {
    clearFault();
    enableBias(true);
    delay(10);
    uint8_t value = readRegister8(REG_CONFIG);
    value |= CONFIG_1SHOT;
    writeRegister8(REG_CONFIG, value);
    delay(65);

    uint16_t rtd = readRegister16(REG_RTDMSB);

    enableBias(false);

    // remove fault
    rtd >>= 1;
    return rtd;
}

uint8_t Max31865Bus::readFault(void) {
    uint8_t value = readRegister8(REG_CONFIG);
    value &= 0x11;  // keep the wire and filter bits
    writeRegister8(REG_CONFIG, (uint8_t)(value | CONFIG_FAULT_AUTO));
    delay(1);
    return readRegister8(REG_FAULTSTAT);
}

void Max31865Bus::clearFault(void) {
    uint8_t value = readRegister8(REG_CONFIG);
    value &= (uint8_t)~0x2C;
    value |= CONFIG_FAULTSTAT;
    writeRegister8(REG_CONFIG, value);
}

void Max31865Bus::enableBias(bool on) {
    uint8_t value = readRegister8(REG_CONFIG);
    if(on)
        value |= CONFIG_BIAS;
    else
        value &= (uint8_t)~CONFIG_BIAS;
    writeRegister8(REG_CONFIG, value);
}

void Max31865Bus::autoConvert(bool on) {
    uint8_t value = readRegister8(REG_CONFIG);
    if(on)
        value |= CONFIG_MODEAUTO;
    else
        value &= (uint8_t)~CONFIG_MODEAUTO;
    writeRegister8(REG_CONFIG, value);
}

void Max31865Bus::enable50Hz(bool on) {
    uint8_t value = readRegister8(REG_CONFIG);
    if(on)
        value |= CONFIG_FILT50HZ;
    else
        value &= (uint8_t)~CONFIG_FILT50HZ;
    writeRegister8(REG_CONFIG, value);
}

void Max31865Bus::setThresholds(uint16_t lower, uint16_t upper) {
    writeRegister8(REG_LFAULTLSB, (uint8_t)(lower & 0xFF));
    writeRegister8(REG_LFAULTMSB, (uint8_t)(lower >> 8));
    writeRegister8(REG_HFAULTLSB, (uint8_t)(upper & 0xFF));
    writeRegister8(REG_HFAULTMSB, (uint8_t)(upper >> 8));
}

void Max31865Bus::setWires(max31865_numwires_t wires) {
    uint8_t value = readRegister8(REG_CONFIG);
    if(wires == MAX31865_3WIRE)
        value |= CONFIG_3WIRE;
    else
        value &= (uint8_t)~CONFIG_3WIRE;  // 2 or 4 wire
    writeRegister8(REG_CONFIG, value);
}

uint8_t Max31865Bus::readRegister8(uint8_t address) {
    uint8_t value = 0;
    readRegisterN(address, &value, 1);
    return value;
}

uint16_t Max31865Bus::readRegister16(uint8_t address) {
    uint8_t buffer[2] = {0, 0};
    readRegisterN(address, buffer, 2);
    return (uint16_t)((buffer[0] << 8) | buffer[1]);
}

// One register access: the bus is locked for this transfer only.
void Max31865Bus::readRegisterN(uint8_t address, uint8_t* buffer, uint8_t count) {
    uint8_t tx[4] = {(uint8_t)(address & 0x7F), 0, 0, 0}, rx[4] = {0, 0, 0, 0};
    if(count > 3) count = 3;
    spi_bus_lock();
    spi_bus_select(cs);
    spi_bus_transfer(tx, rx, (size_t)count + 1);
    spi_bus_deselect(cs);
    spi_bus_unlock();
    for(uint8_t index = 0; index < count; index++)
        buffer[index] = rx[index + 1];
}

void Max31865Bus::writeRegister8(uint8_t address, uint8_t value) {
    uint8_t tx[2] = {(uint8_t)(address | 0x80), value};
    spi_bus_lock();
    spi_bus_select(cs);
    spi_bus_transfer(tx, NULL, 2);
    spi_bus_deselect(cs);
    spi_bus_unlock();
}
