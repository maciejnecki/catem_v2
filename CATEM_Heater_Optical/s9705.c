// S9705 edge counter, see s9705.h. Copied unchanged from esp_firmware/main/s9705.c.
#include "s9705.h"

#include "driver/gpio.h"
#include "driver/pulse_cnt.h"
#include "esp_err.h"

// The hardware counter is 16-bit; the driver adds up each wrap at this limit
#define HARDWARE_LIMIT 32767

// Pulses shorter than this are ignored as glitches; the S9705's shortest
// pulse is 500 ns (50% duty at 1 MHz)
#define GLITCH_NS 100

static pcnt_unit_handle_t unit;

void s9705_init(void) {
    pcnt_unit_config_t unit_config = {
        .low_limit = -1,
        .high_limit = HARDWARE_LIMIT,
        .flags.accum_count = 1,
    };
    ESP_ERROR_CHECK(pcnt_new_unit(&unit_config, &unit));
    pcnt_glitch_filter_config_t filter = {.max_glitch_ns = GLITCH_NS};
    ESP_ERROR_CHECK(pcnt_unit_set_glitch_filter(unit, &filter));

    // Rising edges count up, falling edges are ignored
    pcnt_chan_config_t channel_config = {.edge_gpio_num = S9705_PIN, .level_gpio_num = -1};
    pcnt_channel_handle_t channel;
    ESP_ERROR_CHECK(pcnt_new_channel(unit, &channel_config, &channel));
    ESP_ERROR_CHECK(pcnt_channel_set_edge_action(
        channel, PCNT_CHANNEL_EDGE_ACTION_INCREASE, PCNT_CHANNEL_EDGE_ACTION_HOLD));

    // The driver turns on a pull-up; a pull-down instead makes an absent or
    // disabled S9705 (output high impedance) read a steady 0 Hz
    gpio_pullup_dis(S9705_PIN);
    gpio_pulldown_en(S9705_PIN);

    // The driver adds a wrap to its running total at the limit
    ESP_ERROR_CHECK(pcnt_unit_add_watch_point(unit, HARDWARE_LIMIT));
    ESP_ERROR_CHECK(pcnt_unit_enable(unit));
    ESP_ERROR_CHECK(pcnt_unit_clear_count(unit));
    ESP_ERROR_CHECK(pcnt_unit_start(unit));
}

void s9705_clear(void) {
    pcnt_unit_clear_count(unit);
}

uint32_t s9705_count(void) {
    int count = 0;
    pcnt_unit_get_count(unit, &count);
    return (uint32_t)count;
}
