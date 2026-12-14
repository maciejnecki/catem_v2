// The Arduino core releases the Bluetooth controller memory at boot unless
// a Bluetooth library is linked (esp32-hal-misc.c: initArduino). ble_link.c
// uses NimBLE directly, not the Arduino BLE library, so it overrides the
// core's weak bleInUse() to keep that memory.
#include <stdbool.h>

bool bleInUse(void);

bool bleInUse(void) {
    return true;
}
