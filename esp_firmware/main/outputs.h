// Manual outputs: pump, STAT LED, red and blue LED (J12). Off at boot,
// switched only by command:
//   pump on|off          IO11: pump runs at the RV3 setting / control wire 0 V.
//                        Plain high/low only: PWM on IO11 would reach the pump
//                        wire as PWM.
//   stat on|off          IO2, green STAT LED
//   red  on|off|0-100    IO0, brightness in %, PWM 1 kHz (100 = steady on)
//   blue on|off|0-100    IO7, same
//   out                  prints all four
// Without an argument each command toggles. Red and blue are never on
// together: switching one on switches the other off. The current at full
// brightness is set by RV1/RV2.

#pragma once

#include <stdbool.h>
#include <stdint.h>

typedef struct {
    bool pump, stat;
    // Brightness in %, 0 = off
    uint8_t red, blue;
} Outputs;

// All four off.
void outputs_begin(void);

// The current state of the outputs.
Outputs outputs_get(void);

// Prints [OUT] with all four.
void outputs_print(void);

// Runs pump / stat / red / blue / out / outputs; false if the line is not
// one of these.
bool outputs_command(const char* line);
