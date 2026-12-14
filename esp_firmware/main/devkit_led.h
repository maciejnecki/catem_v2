// The ESP32-C6-DevKitC-1's RGB LED: an addressable WS2812 on GPIO8. It has
// no enable pin and keeps whatever colour it last latched (or picked up at
// power-up) until it is sent a new one, so the firmware sends it "off" at
// boot and keeps its data line low.

#pragma once

// Turns the LED off; GPIO8 stays with the RMT channel, held low.
void devkit_led_off(void);
