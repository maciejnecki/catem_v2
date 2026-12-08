// S9705 light-to-frequency converter on GP27 (Pico 2 pin 32): PWM slice 5
// counts every rising edge of its output on channel B in hardware, from dark
// (0-2 Hz) to its 1 MHz maximum. The 16-bit counter's wraps are added up in
// an interrupt. Wiring: S9705 on 3V3(OUT) (pin 36) and GND (pin 28), RESET
// tied to GND (floating, its internal pull-up disables the output).

#pragma once

#include <stdint.h>

#define S9705_PIN 27

// Sets up the counter and starts counting from 0.
void s9705_init(void);

// Starts counting again from 0.
void s9705_clear(void);

// Rising edges since the last clear. A 32-bit running total that wraps after
// 2^32 edges (71 min even at 1 MHz), so counts are subtracted modulo 2^32.
uint32_t s9705_count(void);
