// CATEM ESP32-C6 firmware: streams every ADS1220 conversion of the light
// detector over the native USB port to catem_universal, which does all
// processing and recording, with the mainboard's MAX31865 RTD temperature
// every 10 s. Port of apps/catem_pico/main.c.
//
// Commands (one per line):
//   state   -> @state,<idle|cont>,<version>
//   cont    -> @temp,<C>, then streaming; @err,adc,<regs> if the ADC setup fails
//   stop    ends streaming
//   check   -> @check,<reset regs>,<config regs>,PASS|FAIL,temp,samples,
//              timeouts,dt_min_ms,dt_max_ms,mean_code,sd_code,rtd_C,rtd_fault
// Errors: @err,busy,<state> (cont or check while streaming), @err,unknown,
// @err,long (a line over 95 characters, discarded whole).
//
// While streaming:
//   @rtd,n,temp_C,fault        every RTD_EVERY_SAMPLES, before the @v of sample n;
//                              fault is the MAX31865 status in hex, 00 = none
//   @v,n,code,flag             every conversion; flag - normal, T DRDY timeout, G gap
//   @s,gaps,timeouts,dropped   once per second
//
// While streaming, a line is sent only if the USB buffer has room, so a slow
// or absent host never delays a sample; lines not sent are counted as dropped.

#include <math.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#include "ads1220.h"
#include "driver/usb_serial_jtag.h"
#include "esp_err.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "max31865.h"
#include "spi_bus.h"

#define VERSION       "2.0.0"
#define SAMPLES_PER_S 20

// A conversion later than this after the previous one is flagged 'G'
#define GAP_MS 75

// The RTD is read every 10 s
#define RTD_EVERY_SAMPLES (10 * SAMPLES_PER_S)

// Conversions taken by check
#define CHECK_SAMPLES 20

// Replies while idle give up after this if the host does not read
#define SEND_TIMEOUT_MS 2000

// USB buffers in bytes
#define USB_TX_BUFFER 1024
#define USB_RX_BUFFER 256

typedef enum { StateIdle, StateCont } State;
static const char* const state_names[] = {"idle", "cont"};

// Streaming state and its counters, reset by cont
static State state;
static uint32_t sample_count, gaps, timeouts, dropped, last_sample_ms;

static uint32_t now_ms(void) {
    return (uint32_t)(esp_timer_get_time() / 1000);
}

// Sends the whole line now or nothing: the driver takes a line only if all
// of it fits in its buffer.
static bool send_now(const char* text, size_t length) {
    return usb_serial_jtag_is_connected() && usb_serial_jtag_write_bytes(text, length, 0) == (int)length;
}

// Waits for room in the USB buffer, up to SEND_TIMEOUT_MS.
static bool send_wait(const char* text, size_t length) {
    return usb_serial_jtag_is_connected() &&
           usb_serial_jtag_write_bytes(text, length, pdMS_TO_TICKS(SEND_TIMEOUT_MS)) == (int)length;
}

// Formats and sends one line. While streaming it never waits: a line that
// does not fit now is counted as dropped. While idle it waits for room.
static void reply(const char* format, ...) __attribute__((format(printf, 1, 2)));
static void reply(const char* format, ...) {
    char line[256];
    va_list arguments;
    va_start(arguments, format);
    int length = vsnprintf(line, sizeof(line) - 1, format, arguments);
    va_end(arguments);
    if(length < 0) return;
    if((size_t)length > sizeof(line) - 2) length = sizeof(line) - 2;
    line[length++] = '\n';

    if(state == StateCont) {
        if(!send_now(line, (size_t)length)) dropped++;
    } else {
        send_wait(line, (size_t)length);
    }
}

// Sets up the ADC; on failure powers it down and sends the register readback.
static bool adc_start(void) {
    uint8_t regs[4];
    if(ads1220_setup(regs)) return true;
    ads1220_powerdown();
    reply("@err,adc,%02X %02X %02X %02X", regs[0], regs[1], regs[2], regs[3]);
    return false;
}

// Starts streaming with fresh counters; the board temperature goes first.
static void cmd_cont(void) {
    if(!adc_start()) return;
    sample_count = 0;
    gaps = 0;
    timeouts = 0;
    dropped = 0;
    reply("@temp,%.2f", (double)ads1220_read_temp());
    state = StateCont;
}

// Ends streaming and stops the ADC.
static void cmd_stop(void) {
    if(state != StateCont) return;
    ads1220_powerdown();
    state = StateIdle;
}

// Self-test: ADC register readback after a reset and after the setup, the
// board temperature, then CHECK_SAMPLES conversions for timeouts, spacing
// and noise; then one RTD reading. The ADC is powered down afterwards.
static void cmd_check(void) {
    uint8_t reset_regs[4], setup_regs[4];
    ads1220_reset_readback(reset_regs);
    bool setup_ok = ads1220_setup(setup_regs);
    float temp = ads1220_read_temp();

    int check_timeouts = 0;
    uint32_t spacing_min_ms = UINT32_MAX, spacing_max_ms = 0, previous_us = 0;
    double sum = 0, sum_squares = 0;
    for(int index = 0; index < CHECK_SAMPLES; index++) {
        int32_t code;
        if(!ads1220_read_sample(&code)) check_timeouts++;
        uint32_t read_us = (uint32_t)esp_timer_get_time();
        if(index > 0) {
            uint32_t spacing_ms = (read_us - previous_us + 500) / 1000;
            if(spacing_ms < spacing_min_ms) spacing_min_ms = spacing_ms;
            if(spacing_ms > spacing_max_ms) spacing_max_ms = spacing_ms;
        }
        previous_us = read_us;
        sum += code;
        sum_squares += (double)code * code;
    }
    ads1220_powerdown();

    uint8_t rtd_fault;
    float rtd_temp = max31865_read(&rtd_fault);

    double mean = sum / CHECK_SAMPLES;
    double variance = sum_squares / CHECK_SAMPLES - mean * mean;
    reply(
        "@check,%02X %02X %02X %02X,%02X %02X %02X %02X,%s,%.2f,%d,%d,%lu,%lu,%.1f,%.1f,%.2f,%02X",
        reset_regs[0], reset_regs[1], reset_regs[2], reset_regs[3],
        setup_regs[0], setup_regs[1], setup_regs[2], setup_regs[3],
        setup_ok ? "PASS" : "FAIL",
        (double)temp,
        CHECK_SAMPLES,
        check_timeouts,
        (unsigned long)spacing_min_ms,
        (unsigned long)spacing_max_ms,
        mean,
        variance > 0 ? sqrt(variance) : (double)0,
        (double)rtd_temp,
        rtd_fault);
}

// Runs one command line.
static void command(const char* line) {
    bool starts_adc = strcmp(line, "cont") == 0 || strcmp(line, "check") == 0;
    if(strcmp(line, "state") == 0) {
        reply("@state,%s,%s", state_names[state], VERSION);
    } else if(strcmp(line, "stop") == 0) {
        cmd_stop();
    } else if(starts_adc && state != StateIdle) {
        reply("@err,busy,%s", state_names[state]);
    } else if(strcmp(line, "cont") == 0) {
        cmd_cont();
    } else if(strcmp(line, "check") == 0) {
        cmd_check();
    } else if(line[0]) {
        reply("@err,unknown");
    }
}

// Reads the waiting command characters without blocking. A line longer than
// the buffer is discarded whole and answered with @err,long.
static void poll_commands(void) {
    static char line[96];
    static size_t length;
    static bool too_long;
    char received[64];
    int count;
    while((count = usb_serial_jtag_read_bytes(received, sizeof(received), 0)) > 0) {
        for(int index = 0; index < count; index++) {
            char character = received[index];
            if(character == '\n' || character == '\r') {
                line[length] = 0;
                if(too_long)
                    reply("@err,long");
                else
                    command(line);
                length = 0;
                too_long = false;
            } else if(length < sizeof(line) - 1) {
                line[length++] = character;
            } else {
                too_long = true;
            }
        }
    }
}

// Reads one conversion and sends it with its flag: 'T' for a DRDY timeout
// (the data is read anyway), 'G' if it came more than GAP_MS after the
// previous one. A timeout is usually late as well; it is flagged 'T' only.
// Every RTD_EVERY_SAMPLES the RTD is read right after the conversion, while
// the ADC is deselected, and sent ahead of it. The counters follow once per
// second.
static void sample_step(void) {
    int32_t code;
    bool ready = ads1220_read_sample(&code);
    uint32_t sample_ms = now_ms();

    char flag = '-';
    if(!ready) {
        flag = 'T';
        timeouts++;
    } else if(sample_count > 0 && sample_ms - last_sample_ms > GAP_MS) {
        flag = 'G';
        gaps++;
    }
    last_sample_ms = sample_ms;

    if(sample_count % RTD_EVERY_SAMPLES == 0) {
        uint8_t rtd_fault;
        float rtd_temp = max31865_read(&rtd_fault);
        reply("@rtd,%lu,%.2f,%02X", (unsigned long)sample_count, (double)rtd_temp, rtd_fault);
    }

    reply("@v,%lu,%ld,%c", (unsigned long)sample_count, (long)code, flag);
    sample_count++;
    if(sample_count % SAMPLES_PER_S == 0)
        reply("@s,%lu,%lu,%lu", (unsigned long)gaps, (unsigned long)timeouts, (unsigned long)dropped);
}

void app_main(void) {
    usb_serial_jtag_driver_config_t usb = {.tx_buffer_size = USB_TX_BUFFER, .rx_buffer_size = USB_RX_BUFFER};
    ESP_ERROR_CHECK(usb_serial_jtag_driver_install(&usb));

    // Both chips deselected first; the RTD bias stays on from here on
    spi_bus_init();
    max31865_start();
    ads1220_powerdown();

    // Commands, then one conversion while streaming
    for(;;) {
        poll_commands();
        if(state == StateCont)
            sample_step();
        else
            vTaskDelay(1);
    }
}
