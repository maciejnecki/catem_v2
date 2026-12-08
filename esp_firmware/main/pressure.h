// Pressure sensor U6: XGZP6847D, two chip generations (CFSensor). Read only
// on request ('monitor'), never by the controller.
//
// The same part number exists with two different chips inside. The firmware
// finds out which one is fitted at boot (and again on 'monitor' / 'i2cscan'):
//
// OLD ("non-C", datasheet v3.0 or earlier), I2C 0x6D:
//   write 0x0A to 0x30 (combined conversion), wait until bit 3 of 0x30 is 0,
//   read 0x06..0x08 = pressure (24 bit signed), 0x09..0x0A = temperature.
//     p [Pa]   = raw_p / K                 (K from the range, see below)
//     T [degC] = raw_t / 256
//
// NEW ("C series", datasheet after v3.0), I2C 0x58:   <- fitted on this board
//   0x00 ID (reads 0x58), 0x20/0x21 temperature calibration (read once).
//   write 0x01 to 0x01 (start one measurement), wait 20 ms,
//   read 0x04..0x06 = pressure (24 bit signed), 0x07..0x08 = temperature.
//     p [Pa]   = raw_p / 2^21 * span       span = PMAX - PMIN of the range, Pa
//     T [degC] = (raw_t - offset) / 2^shift + 25
//                offset = +-2^(reg20 & 0x7F), sign = bit 7 of reg20
//                shift  = reg21 / 10 (integer division)
//
// Range of the fitted sensor: -100..0 kPa (vacuum)
//   -> span 100000 Pa (new chip), K 64 (old chip). Vacuum reads negative.
// Other ranges: 'set press_span <Pa>' (new chip) or 'set press_k <K>' (old
// chip), stored at once (NVS key "pressure"), separate from the profiles.
//   K table, old chip (K follows the size of the range):
//     500 < P <= 1000 kPa  8      260 < P <= 500  16     131 < P <= 260  32
//      65 < P <=  131     64       32 < P <=  65 128      16 < P <=  32 256
//       8 < P <=   16    512        4 < P <=   8 1024      2 <= P <=  4 2048
//       1 <= P <   2    4096             P <   1 8192

#pragma once

#include <stdbool.h>

// Loads the stored range settings and looks for the sensor. The I2C bus
// must be running (room_begin).
void pressure_begin(void);

// Prints the pressure and the sensor's temperature, for 'monitor'. Tries
// the sensor even if it was missing at boot.
void pressure_print(void);

// Which chip was found, for 'status'.
const char* pressure_chip_name(void);

// The range settings: K (old chip; 0 = raw counts) and span in Pa (new chip).
float pressure_k(void);
float pressure_span(void);

// Sets and stores a range setting; false (with the reason printed) if the
// value is out of range.
bool pressure_set_k(float value);
bool pressure_set_span(float value);

// 'i2cscan': checks the idle level of both bus lines (board pull-ups R27/R28
// only, ESP pull-ups off) and lists every address that answers.
void pressure_i2c_scan(void);
