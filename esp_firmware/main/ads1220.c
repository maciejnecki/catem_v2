// ADS1220 driver, see ads1220.h.
#include "ads1220.h"

#include <string.h>

#include "esp_rom_sys.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "spi_bus.h"

#define CS_PIN SPI_PIN_CS_ADS1220

#define CMD_POWERDOWN 0x02
#define CMD_RESET     0x06
#define CMD_START     0x08
#define CMD_RDATA     0x10
#define CMD_RREG      0x20
#define CMD_WREG      0x40

// AINP = AIN0, AINN = AIN1, gain 1, PGA bypassed
#define REG0_AIN01 0x01
// 20 SPS, normal mode, continuous conversion
#define REG1_NORMAL 0x04
// As above, temperature sensor on
#define REG1_TEMP 0x06
// External reference REFP0/REFN0, 50/60 Hz rejection
#define REG2 0x50
// DRDYM = 1: DOUT/DRDY combined
#define REG3 0x02

// The conversion period is 50 ms at 20 SPS
#define DRDY_HOLDOFF_US 30000
#define DRDY_TIMEOUT_US 120000

static const uint8_t expected_regs[4] = {REG0_AIN01, REG1_NORMAL, REG2, REG3};

static uint32_t last_read_us;

static uint32_t now_us(void) {
    return (uint32_t)esp_timer_get_time();
}

// Selects the ADC, clocks out the bytes and deselects it.
static void write_bytes(const uint8_t* bytes, size_t length) {
    spi_bus_select(CS_PIN);
    spi_bus_transfer(bytes, NULL, length);
    spi_bus_deselect(CS_PIN);
}

static void send_cmd(uint8_t cmd) {
    write_bytes(&cmd, 1);
}

static void write_reg(uint8_t reg, uint8_t value) {
    uint8_t bytes[2] = {CMD_WREG | (reg << 2), value};
    write_bytes(bytes, 2);
}

static void write_regs(const uint8_t regs[4]) {
    uint8_t bytes[5] = {CMD_WREG | 0x03, regs[0], regs[1], regs[2], regs[3]};
    write_bytes(bytes, 5);
}

static void read_regs(uint8_t regs[4]) {
    uint8_t tx[5] = {CMD_RREG | 0x03, 0, 0, 0, 0}, rx[5];
    spi_bus_select(CS_PIN);
    spi_bus_transfer(tx, rx, 5);
    spi_bus_deselect(CS_PIN);
    memcpy(regs, rx + 1, 4);
}

void ads1220_powerdown(void) {
    send_cmd(CMD_POWERDOWN);
}

// Waits for DOUT/DRDY low with CS low, then reads with RDATA. The hold-off
// stops a level left over from the previous read being taken as data ready.
// Both waits yield in 1 ms steps so the other FreeRTOS tasks keep running.
bool ads1220_read_sample(int32_t* code) {
    while(now_us() - last_read_us < DRDY_HOLDOFF_US)
        vTaskDelay(1);

    bool ready = false;
    uint32_t start_us = now_us();
    spi_bus_select(CS_PIN);
    while(now_us() - start_us < DRDY_TIMEOUT_US) {
        if(spi_bus_miso_low()) {
            ready = true;
            break;
        }
        vTaskDelay(1);
    }

    uint8_t tx[4] = {CMD_RDATA, 0, 0, 0}, rx[4];
    spi_bus_transfer(tx, rx, 4);
    spi_bus_deselect(CS_PIN);
    last_read_us = now_us();

    int32_t value = ((int32_t)rx[1] << 16) | ((int32_t)rx[2] << 8) | rx[3];
    if(value & 0x800000) value -= 0x1000000;
    *code = value;
    return ready;
}

// Starts a new conversion and discards it, so the next sample is clean.
static void restart(void) {
    send_cmd(CMD_START);
    int32_t discard;
    ads1220_read_sample(&discard);
}

void ads1220_reset_readback(uint8_t regs[4]) {
    send_cmd(CMD_RESET);
    esp_rom_delay_us(1000);
    read_regs(regs);
}

bool ads1220_setup(uint8_t regs[4]) {
    send_cmd(CMD_RESET);
    esp_rom_delay_us(1000);
    write_regs(expected_regs);
    read_regs(regs);
    send_cmd(CMD_START);
    return memcmp(regs, expected_regs, 4) == 0;
}

float ads1220_read_temp(void) {
    int32_t code;
    write_reg(1, REG1_TEMP);
    restart();
    ads1220_read_sample(&code);
    write_reg(1, REG1_NORMAL);

    // The first sample after the switch back is discarded
    restart();

    // 14-bit, left-justified; 0.03125 °C per LSB
    return (float)(code >> 10) * 0.03125f;
}
