// MAX31865 RTD converter on the ESP32-C6 mainboard, on the shared SPI bus
// (spi_bus.h): PT1000, 2-wire, 4.293 kOhm reference, 50 Hz filter, bias on
// and converting continuously from max31865_start().

#pragma once

#include <stdint.h>

// Turns the bias on and starts continuous conversion; call once at power-up.
void max31865_start(void);

// Latest conversion in °C. fault receives the fault status register (0 = no
// fault); after a fault the status is cleared and the temperature is not valid.
float max31865_read(uint8_t* fault);
