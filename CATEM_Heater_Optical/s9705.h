// S9705 light-to-frequency converter on IO3: the C6's pulse counter counts
// every rising edge of its output in hardware, from dark (0-2 Hz) to its
// 1 MHz maximum, with no CPU load. Wiring: S9705 on 3.3 V (so its output
// swings 0-3.3 V; the C6's pins are not 5 V tolerant), RESET tied to GND
// (floating, its internal pull-up disables the output).

#pragma once

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define S9705_PIN 3

// Sets up the counter and starts counting from 0.
void s9705_init(void);

// Starts counting again from 0.
void s9705_clear(void);

// Rising edges since the last clear. A 32-bit running total that wraps after
// 2^32 edges (71 min even at 1 MHz), so counts are subtracted modulo 2^32.
uint32_t s9705_count(void);

#ifdef __cplusplus
}
#endif
