// ADS1220 driver, see ads1220.h.
#include "ads1220.h"

#include <string.h>

#include "hardware/spi.h"
#include "pico/stdlib.h"

#define PIN_MISO 16 // J1.8 DOUT/DRDY
#define PIN_CS   17 // J1.5 CS
#define PIN_SCK  18 // J1.6 SCLK
#define PIN_MOSI 19 // J1.7 DIN
#define SPI_PORT spi0
#define SPI_HZ   250000 // Design Ch. 21.3: 100-500 kHz

#define CMD_POWERDOWN 0x02
#define CMD_RESET     0x06
#define CMD_START     0x08
#define CMD_RDATA     0x10
#define CMD_RREG      0x20
#define CMD_WREG      0x40

#define REG0_AIN01  0x01 // AINP = AIN0, AINN = AIN1, gain 1, PGA bypassed
#define REG1_NORMAL 0x04 // 20 SPS, normal mode, continuous conversion
#define REG1_TEMP   0x06 // as above, temperature sensor on
#define REG2        0x50 // external reference REFP0/REFN0, 50/60 Hz rejection
#define REG3        0x02 // DRDYM = 1: DOUT/DRDY combined

#define DRDY_HOLDOFF_US 30000 // conversion period is 50 ms at 20 SPS
#define DRDY_TIMEOUT_US 120000

static const uint8_t ads1220_expected_regs[4] = {REG0_AIN01, REG1_NORMAL, REG2, REG3};

static uint32_t last_read_us;

static void cs_low(void) {
    gpio_put(PIN_CS, 0);
    sleep_us(1);
}

static void cs_high(void) {
    sleep_us(1);
    gpio_put(PIN_CS, 1);
    sleep_us(1);
}

static void spi_write(const uint8_t* buf, size_t len) {
    cs_low();
    spi_write_blocking(SPI_PORT, buf, len);
    cs_high();
}

static void send_cmd(uint8_t cmd) {
    spi_write(&cmd, 1);
}

static void write_reg(uint8_t reg, uint8_t val) {
    uint8_t buf[2] = {CMD_WREG | (reg << 2), val};
    spi_write(buf, 2);
}

static void write_regs(const uint8_t r[4]) {
    uint8_t buf[5] = {CMD_WREG | 0x03, r[0], r[1], r[2], r[3]};
    spi_write(buf, 5);
}

static void read_regs(uint8_t r[4]) {
    uint8_t cmd = CMD_RREG | 0x03;
    cs_low();
    spi_write_blocking(SPI_PORT, &cmd, 1);
    spi_read_blocking(SPI_PORT, 0x00, r, 4);
    cs_high();
}

void ads1220_init(void) {
    gpio_init(PIN_CS);
    gpio_set_dir(PIN_CS, GPIO_OUT);
    gpio_put(PIN_CS, 1);
    spi_init(SPI_PORT, SPI_HZ);
    spi_set_format(SPI_PORT, 8, SPI_CPOL_0, SPI_CPHA_1, SPI_MSB_FIRST); // SPI mode 1
    gpio_set_function(PIN_SCK, GPIO_FUNC_SPI);
    gpio_set_function(PIN_MOSI, GPIO_FUNC_SPI);
    gpio_set_function(PIN_MISO, GPIO_FUNC_SPI);

    // MISO pulled up, so a light detector that does not answer (unpowered or
    // unplugged) reads FF with DRDY timeouts instead of zeros that look valid
    gpio_pull_up(PIN_MISO);

    last_read_us = time_us_32();
}

void ads1220_powerdown(void) {
    send_cmd(CMD_POWERDOWN);
}

// Waits for DOUT/DRDY low with CS low, then reads with RDATA. The hold-off
// stops a level left over from the previous read being taken as data ready.
bool ads1220_read_sample(int32_t* code) {
    while(time_us_32() - last_read_us < DRDY_HOLDOFF_US)
        tight_loop_contents();

    bool ready = false;
    uint32_t t0 = time_us_32();
    cs_low();
    while(time_us_32() - t0 < DRDY_TIMEOUT_US) {
        if(!gpio_get(PIN_MISO)) {
            ready = true;
            break;
        }
    }

    uint8_t cmd = CMD_RDATA, b[3];
    spi_write_blocking(SPI_PORT, &cmd, 1);
    spi_read_blocking(SPI_PORT, 0x00, b, 3);
    cs_high();
    last_read_us = time_us_32();

    int32_t v = ((int32_t)b[0] << 16) | ((int32_t)b[1] << 8) | b[2];
    if(v & 0x800000) v -= 0x1000000;
    *code = v;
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
    sleep_ms(1);
    read_regs(regs);
}

bool ads1220_setup(uint8_t regs[4]) {
    send_cmd(CMD_RESET);
    sleep_ms(1);
    write_regs(ads1220_expected_regs);
    read_regs(regs);
    send_cmd(CMD_START);
    return memcmp(regs, ads1220_expected_regs, 4) == 0;
}

float ads1220_read_temp(void) {
    int32_t c;
    write_reg(1, REG1_TEMP);
    restart();
    ads1220_read_sample(&c);
    write_reg(1, REG1_NORMAL);
    // The first sample after the switch back is discarded.
    restart();
    return (c >> 10) * 0.03125f; // 14-bit, left-justified
}
