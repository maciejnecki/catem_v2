// Host link: the native USB port and Bluetooth LE (ble_link.h) carry the
// same text lines. Replies and the stream go to the host that sent the last
// command, so a USB cable used only for power does not take the stream away
// from a Bluetooth host; universal claims the link with "state" on connect.

#pragma once

#include <stdbool.h>
#include <stddef.h>

void link_init(void);

// Reads the waiting command bytes without blocking, USB first. Returns the
// count; the link they came from becomes the active one.
int link_read(char* buffer, size_t size);

// Sends the whole line on the active link now, or nothing.
bool link_send_now(const char* text, size_t length);

// As link_send_now, but waits up to timeout_ms for room.
bool link_send_wait(const char* text, size_t length, unsigned timeout_ms);
