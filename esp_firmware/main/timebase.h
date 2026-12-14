// Millisecond clock and waits for the heater modules: a 32-bit millisecond
// count since boot that wraps after 49 days (differences of two readings
// stay correct across the wrap), and waits that let the other tasks run.

#pragma once

#include <stdint.h>

#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

// Milliseconds since boot, wrapping at 2^32.
static inline uint32_t now_ms(void) {
    return (uint32_t)(esp_timer_get_time() / 1000);
}

// Waits the given milliseconds (1 ms ticks), yielding to the other tasks.
static inline void delay_ms(uint32_t milliseconds) {
    vTaskDelay(pdMS_TO_TICKS(milliseconds));
}
