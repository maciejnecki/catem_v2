// Pin map of the ESP32-C6-DevKitC-1 on control board rev 2.8, apart from the
// shared SPI bus (spi_bus.h) and the S9705 input (s9705.h). None of these is
// a C6 strapping pin (4, 5, 8, 9, 15).
//
//   IO10  HEAT_EN to the UCC27511 gate driver, high = heater on
//   IO11  PUMP_EN, high = pump runs at the RV3 setting
//   IO2   green STAT LED (via R26), high = on
//   IO0   J12 red channel (2N7002 gate), high = on, PWM
//   IO7   J12 blue channel (2N7002 gate), high = on, PWM
//   IO18  I2C SDA: TMP117 (J11), pressure sensor U6, J9
//   IO1   I2C SCL
//
// Do not flash an older pin map onto a DevKit that sits in the board: the
// old MAX31865 CS 10 and MOSI 11 are the heater and pump enables here.

#pragma once

#define PIN_HEATER   10
#define PIN_PUMP     11
#define PIN_STAT     2
#define PIN_LED_RED  0
#define PIN_LED_BLUE 7
#define PIN_I2C_SDA  18
#define PIN_I2C_SCL  1
