// CATEM ESP32-C6 firmware: streams every ADS1220 conversion of the light
// detector to catem_universal, which does all processing and recording, with
// the mainboard's MAX31865 RTD temperature every 10 s and the S9705 light-to-
// frequency converter's edge count with every conversion. The host connects by
// the native USB port or Bluetooth LE (link.h). Port of
// apps/catem_pico/main.c.
//
// Commands (one per line):
//   state   -> @state,<idle|cont>,<version>
//   cont    -> @temp,<C>, then streaming; if the ADC setup fails, @err,adc,<regs>
//              (no @temp) and streaming without the light detector (flag X)
//   stop    ends streaming
//   temp    -> @temp,<C> while streaming: one conversion of the ADC's
//              temperature sensor, so the next sample comes late (flag G);
//              @err,idle when not streaming, @err,noadc without the light
//              detector
//   check   -> @check,<reset regs>,<config regs>,PASS|FAIL,temp,samples,
//              timeouts,dt_min_ms,dt_max_ms,mean_code,sd_code,rtd_C,rtd_fault,
//              s9705_hz (S9705 edges over the 20 conversions)
// Errors: @err,busy,<state> (cont or check while streaming), @err,unknown,
// @err,long (a line over 95 characters, discarded whole).
//
// While streaming:
//   @rtd,n,temp_C,fault        every RTD_EVERY_SAMPLES, before the @v of sample n;
//                              fault is the MAX31865 status in hex, 00 = none
//   @f,n,count                 every conversion, before its @v: S9705 rising edges
//                              since cont, a 32-bit total that wraps (s9705.h)
//   @v,n,code,flag             every conversion; flag - normal, T DRDY timeout, G gap,
//                              X no light detector (code 0, not a reading)
//   @s,gaps,timeouts,dropped   once per second
//
// While streaming, a line is sent only if the link has room for all of it, so
// a slow or absent host never delays a sample; lines not sent are counted as
// dropped.

#include <math.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#include "ads1220.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "link.h"
#include "max31865.h"
#include "s9705.h"
#include "spi_bus.h"

#define VERSION       "2.2.0"
#define SAMPLES_PER_S 20

// A conversion later than this after the previous one is flagged 'G'
#define GAP_MS 75

// The RTD is read every 10 s
#define RTD_EVERY_SAMPLES (10 * SAMPLES_PER_S)

// Sample period without the light detector: its 20 SPS cadence
#define SAMPLE_PERIOD_US (1000000 / SAMPLES_PER_S)

// Conversions taken by check
#define CHECK_SAMPLES 20

// Replies while idle give up after this if the host does not read
#define SEND_TIMEOUT_MS 2000

typedef enum { StateIdle, StateCont } State;
static const char* const state_names[] = {"idle", "cont"};

// Streaming state and its counters, reset by cont
static State state;
static uint32_t sample_count, gaps, timeouts, dropped, last_sample_ms;

// Whether the light detector's ADC set up at cont; without it the samples
// are timed by next_sample_us
static bool adc_present;
static int64_t next_sample_us;

static uint32_t now_ms(void) {
    return (uint32_t)(esp_timer_get_time() / 1000);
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
        if(!link_send_now(line, (size_t)length)) dropped++;
    } else {
        link_send_wait(line, (size_t)length, SEND_TIMEOUT_MS);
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

// Starts streaming with fresh counters (the S9705 count too); the board
// temperature goes first. Without a working light detector (after @err,adc)
// it streams anyway, so the S9705 counts still come through.
static void cmd_cont(void) {
    adc_present = adc_start();
    s9705_clear();
    sample_count = 0;
    gaps = 0;
    timeouts = 0;
    dropped = 0;
    if(adc_present) reply("@temp,%.2f", (double)ads1220_read_temp());
    next_sample_us = esp_timer_get_time();
    state = StateCont;
}

// Without the light detector, waits for the next sample time, keeping its
// 50 ms cadence; after a stall it starts again from now rather than catching up.
static void wait_sample_period(void) {
    next_sample_us += SAMPLE_PERIOD_US;
    int64_t now_us = esp_timer_get_time();
    if(now_us - next_sample_us > SAMPLE_PERIOD_US) next_sample_us = now_us;
    while(esp_timer_get_time() < next_sample_us)
        vTaskDelay(1);
}

// Reads the board temperature while streaming: the ADC converts its
// temperature sensor once and goes back to the light detector, so the next
// sample comes late and is flagged G.
static void cmd_temp(void) {
    if(state != StateCont) {
        reply("@err,idle");
        return;
    }
    if(!adc_present) {
        reply("@err,noadc");
        return;
    }
    reply("@temp,%.2f", (double)ads1220_read_temp());
}

// Ends streaming and stops the ADC.
static void cmd_stop(void) {
    if(state != StateCont) return;
    ads1220_powerdown();
    state = StateIdle;
}

// Self-test: ADC register readback after a reset and after the setup, the
// board temperature, then CHECK_SAMPLES conversions for timeouts, spacing
// and noise, with the S9705 frequency over them; then one RTD reading. The
// ADC is powered down afterwards.
static void cmd_check(void) {
    uint8_t reset_regs[4], setup_regs[4];
    ads1220_reset_readback(reset_regs);
    bool setup_ok = ads1220_setup(setup_regs);
    float temp = ads1220_read_temp();

    int check_timeouts = 0;
    uint32_t spacing_min_ms = UINT32_MAX, spacing_max_ms = 0, previous_us = 0;
    double sum = 0, sum_squares = 0;
    uint32_t edges_start = s9705_count();
    int64_t edges_start_us = esp_timer_get_time();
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
    uint32_t edges = s9705_count() - edges_start;
    double edges_seconds = (double)(esp_timer_get_time() - edges_start_us) / 1e6;
    ads1220_powerdown();

    uint8_t rtd_fault;
    float rtd_temp = max31865_read(&rtd_fault);

    double mean = sum / CHECK_SAMPLES;
    double variance = sum_squares / CHECK_SAMPLES - mean * mean;
    reply(
        "@check,%02X %02X %02X %02X,%02X %02X %02X %02X,%s,%.2f,%d,%d,%lu,%lu,%.1f,%.1f,%.2f,%02X,%.2f",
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
        rtd_fault,
        edges / edges_seconds);
}

// Runs one command line.
static void command(const char* line) {
    bool starts_adc = strcmp(line, "cont") == 0 || strcmp(line, "check") == 0;
    if(strcmp(line, "state") == 0) {
        reply("@state,%s,%s", state_names[state], VERSION);
    } else if(strcmp(line, "stop") == 0) {
        cmd_stop();
    } else if(strcmp(line, "temp") == 0) {
        cmd_temp();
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
    while((count = link_read(received, sizeof(received))) > 0) {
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
// Without the light detector the sample is only a time step, flagged 'X'.
// Every RTD_EVERY_SAMPLES the RTD is read right after the conversion, while
// the ADC is deselected, and sent ahead of it. The S9705 count is taken with
// each conversion and sent just before it. The counters follow once per
// second.
static void sample_step(void) {
    int32_t code = 0;
    bool ready = true;
    if(adc_present)
        ready = ads1220_read_sample(&code);
    else
        wait_sample_period();
    uint32_t sample_ms = now_ms();
    uint32_t edges = s9705_count();

    char flag = '-';
    if(!adc_present) {
        flag = 'X';
    } else if(!ready) {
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

    reply("@f,%lu,%lu", (unsigned long)sample_count, (unsigned long)edges);
    reply("@v,%lu,%ld,%c", (unsigned long)sample_count, (long)code, flag);
    sample_count++;
    if(sample_count % SAMPLES_PER_S == 0)
        reply("@s,%lu,%lu,%lu", (unsigned long)gaps, (unsigned long)timeouts, (unsigned long)dropped);
}

void app_main(void) {
    link_init();

    // Both chips deselected first; the RTD bias stays on from here on
    spi_bus_init();
    max31865_start();
    s9705_init();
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
