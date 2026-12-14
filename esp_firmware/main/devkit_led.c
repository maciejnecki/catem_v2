// DevKit RGB LED, see devkit_led.h.
#include "devkit_led.h"

#include <stdint.h>

#include "driver/rmt_tx.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

#define LED_PIN 8

// RMT tick: 0.1 us
#define RESOLUTION_HZ 10000000

// WS2812 bit timing in ticks: a 0 is 0.3 us high, 0.9 us low; a 1 is
// 0.9 us high, 0.3 us low
#define T0_HIGH 3
#define T0_LOW  9
#define T1_HIGH 9
#define T1_LOW  3

// How long to wait for a frame to go out, ms
#define SEND_TIMEOUT_MS 100

// The frame is sent this many times, with a low gap between (a low line
// longer than 50 us latches the frame), so the LED gets a clean reset and
// a good frame even if the line was not stable at boot
#define FRAMES       2
#define FRAME_GAP_MS 1

// Sends green, red, blue all zero. The RMT channel is never released: its
// idle level holds the line low. (Releasing it resets the pin with its
// pull-up on, and the LED takes that high level as a 1 bit: green.)
void devkit_led_off(void) {
    static rmt_channel_handle_t channel;
    static rmt_encoder_handle_t encoder;
    rmt_tx_channel_config_t channel_config = {
        .gpio_num = LED_PIN,
        .clk_src = RMT_CLK_SRC_DEFAULT,
        .resolution_hz = RESOLUTION_HZ,
        .mem_block_symbols = 48,
        .trans_queue_depth = 1,
    };
    rmt_bytes_encoder_config_t encoder_config = {
        .bit0 = {.level0 = 1, .duration0 = T0_HIGH, .level1 = 0, .duration1 = T0_LOW},
        .bit1 = {.level0 = 1, .duration0 = T1_HIGH, .level1 = 0, .duration1 = T1_LOW},
        .flags.msb_first = 1,
    };
    if(!channel && rmt_new_tx_channel(&channel_config, &channel) != ESP_OK) return;
    if(!encoder && rmt_new_bytes_encoder(&encoder_config, &encoder) != ESP_OK) return;
    if(rmt_enable(channel) != ESP_OK) return;

    static const uint8_t off[3] = {0, 0, 0};
    rmt_transmit_config_t transmit_config = {.loop_count = 0, .flags.eot_level = 0};
    for(int frame = 0; frame < FRAMES; frame++) {
        vTaskDelay(pdMS_TO_TICKS(FRAME_GAP_MS));
        if(rmt_transmit(channel, encoder, off, sizeof(off), &transmit_config) != ESP_OK) return;
        rmt_tx_wait_all_done(channel, SEND_TIMEOUT_MS);
    }
}
