// MAX31865 driver, see max31865.h.
#include "max31865.h"

#include <math.h>
#include <string.h>

#include "spi_bus.h"

#define CS_PIN SPI_PIN_CS_MAX31865

#define REG_CONFIG 0x00
#define REG_RTD    0x01
#define REG_FAULT  0x07
#define WRITE      0x80

// Configuration bits; 2-wire is the 3-wire bit left at 0
#define CONFIG_BIAS        0x80
#define CONFIG_AUTO        0x40
#define CONFIG_FAULT_CLEAR 0x02
#define CONFIG_FILTER_50HZ 0x01
#define CONFIG_RUN         (CONFIG_BIAS | CONFIG_AUTO | CONFIG_FILTER_50HZ)

#define REFERENCE_OHM 4293.0f
#define RTD_ZERO_OHM  1000.0f

// Callendar-Van Dusen coefficients (IEC 60751)
#define CVD_A 3.9083e-3f
#define CVD_B -5.775e-7f

static void write_config(uint8_t value) {
    uint8_t tx[2] = {WRITE | REG_CONFIG, value};
    spi_bus_select(CS_PIN);
    spi_bus_transfer(tx, NULL, 2);
    spi_bus_deselect(CS_PIN);
}

// Reads count (at most 2) registers from reg on.
static void read_regs(uint8_t reg, uint8_t* values, size_t count) {
    uint8_t tx[3] = {reg, 0, 0}, rx[3];
    spi_bus_select(CS_PIN);
    spi_bus_transfer(tx, rx, count + 1);
    spi_bus_deselect(CS_PIN);
    memcpy(values, rx + 1, count);
}

// The filter must not change during continuous conversion, so it is set with
// conversion off first; any fault from power-up is cleared on the way.
void max31865_start(void) {
    write_config(CONFIG_BIAS | CONFIG_FILTER_50HZ);
    write_config(CONFIG_RUN | CONFIG_FAULT_CLEAR);
}

// Resistance from the 15-bit ratio to the reference, then the temperature
// from the Callendar-Van Dusen equation for T >= 0 °C, solved for T (below
// 0 °C its missing C term is under 0.001 °C at -20 °C).
float max31865_read(uint8_t* fault) {
    uint8_t rtd[2];
    read_regs(REG_RTD, rtd, 2);
    uint16_t raw = (uint16_t)((rtd[0] << 8) | rtd[1]);

    *fault = 0;
    if(raw & 1) {
        read_regs(REG_FAULT, fault, 1);
        write_config(CONFIG_RUN | CONFIG_FAULT_CLEAR);
    }

    float resistance = (float)(raw >> 1) / 32768.0f * REFERENCE_OHM;
    float discriminant = CVD_A * CVD_A - 4.0f * CVD_B * (1.0f - resistance / RTD_ZERO_OHM);
    return (-CVD_A + sqrtf(discriminant)) / (2.0f * CVD_B);
}
