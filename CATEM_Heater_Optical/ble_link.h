// Bluetooth LE link (NimBLE): a Nordic UART Service style GATT service, so
// the host writes command bytes to RX and receives the text lines as
// notifications from TX. Advertised as "CATEM-xxxx" (the last two bytes of
// the Bluetooth address); one host at a time, no pairing. The transmit power
// is low and a long connection interval is requested, to keep radio bursts
// near the light detector few and weak.

#pragma once

#include <stdbool.h>
#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif

// Starts the Bluetooth stack and advertising.
void ble_link_init(void);

// Reads the command bytes received so far without blocking; returns the count.
int ble_link_read(char* buffer, size_t size);

// True while a host is connected with TX notifications on.
bool ble_link_connected(void);

// Sends the whole line now, split to the connection's packet size, or
// nothing: it goes only if the stack has buffers free for all of it.
bool ble_link_send(const char* text, size_t length);

#ifdef __cplusplus
}
#endif
