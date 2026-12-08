// CATEM Pico firmware: streams every ADS1220 conversion over USB serial to
// catem_universal, which does all processing and recording, with the S9705
// light-to-frequency converter's edge count with every conversion.
//
// Commands (one per line):
//   state   -> @state,<idle|cont>,<version>
//   cont    -> @temp,<C>, then streaming; @err,adc,<regs> if the ADC setup fails
//   stop    ends streaming
//   temp    -> @temp,<C> while streaming: one conversion of the ADC's
//              temperature sensor, so the next sample comes late (flag G);
//              @err,idle when not streaming
//   check   -> @check,<reset regs>,<config regs>,PASS|FAIL,temp,samples,
//              timeouts,dt_min_ms,dt_max_ms,mean_code,sd_code
// Errors: @err,busy,<state> (cont or check while streaming), @err,unknown,
// @err,long (a line over 95 characters, discarded whole).
//
// While streaming:
//   @f,n,count                 every conversion, before its @v: S9705 rising edges
//                              since cont, a 32-bit total that wraps (s9705.h)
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
#include "s9705.h"
#include "pico/stdio_usb.h"
#include "pico/stdlib.h"
#include "tusb.h"

#define VERSION       "2.2.0"
#define SAMPLES_PER_S 20

// A conversion later than this after the previous one is flagged 'G'
#define GAP_MS 75

// Conversions taken by check
#define CHECK_SAMPLES 20

// Replies while idle give up after this if the host does not read
#define SEND_TIMEOUT_US 2000000

#define LED_PIN PICO_DEFAULT_LED_PIN

typedef enum { StateIdle, StateCont } State;
static const char* const state_names[] = {"idle", "cont"};

// Streaming state and its counters, reset by cont
static State state;
static uint32_t sample_count, gaps, timeouts, dropped, last_sample_ms;

static uint32_t now_ms(void) {
    return to_ms_since_boot(get_absolute_time());
}

// Sends only if the whole line fits in the USB buffer now. The buffer holds
// 64 bytes, so a line longer than that never goes this way; the lines sent
// while streaming are about 30 bytes.
static bool send_now(const char* text, size_t length) {
    if(!stdio_usb_connected() || tud_cdc_write_available() < length) return false;
    stdio_put_string(text, (int)length, false, false);
    return true;
}

// Sends the line in pieces as room appears in the USB buffer, giving up
// after SEND_TIMEOUT_US; used only while idle, when nothing else is sent in
// between. A reply such as @check is longer than the 64-byte buffer, so it
// cannot wait to fit whole.
static bool send_wait(const char* text, size_t length) {
    uint32_t start_us = time_us_32();
    while(length > 0) {
        size_t room = stdio_usb_connected() ? tud_cdc_write_available() : 0;
        if(room > 0) {
            size_t piece = length < room ? length : room;
            stdio_put_string(text, (int)piece, false, false);
            text += piece;
            length -= piece;
            continue;
        }
        if(!stdio_usb_connected() || time_us_32() - start_us > SEND_TIMEOUT_US) return false;
        sleep_us(200);
    }
    return true;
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

// Starts streaming with fresh counters (the S9705 count too); the board
// temperature goes first.
static void cmd_cont(void) {
    if(!adc_start()) return;
    s9705_clear();
    sample_count = 0;
    gaps = 0;
    timeouts = 0;
    dropped = 0;
    reply("@temp,%.2f", (double)ads1220_read_temp());
    state = StateCont;
}

// Reads the board temperature while streaming: the ADC converts its
// temperature sensor once and goes back to the light detector, so the next
// sample comes late and is flagged G.
static void cmd_temp(void) {
    if(state != StateCont) {
        reply("@err,idle");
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

// ADC self-test: register readback after a reset and after the setup, the
// board temperature, then CHECK_SAMPLES conversions for timeouts, spacing
// and noise. The ADC is powered down afterwards.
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
        uint32_t read_us = time_us_32();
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

    double mean = sum / CHECK_SAMPLES;
    double variance = sum_squares / CHECK_SAMPLES - mean * mean;
    reply(
        "@check,%02X %02X %02X %02X,%02X %02X %02X %02X,%s,%.2f,%d,%d,%lu,%lu,%.1f,%.1f",
        reset_regs[0], reset_regs[1], reset_regs[2], reset_regs[3],
        setup_regs[0], setup_regs[1], setup_regs[2], setup_regs[3],
        setup_ok ? "PASS" : "FAIL",
        (double)temp,
        CHECK_SAMPLES,
        check_timeouts,
        (unsigned long)spacing_min_ms,
        (unsigned long)spacing_max_ms,
        mean,
        variance > 0 ? sqrt(variance) : (double)0);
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
    int character;
    while((character = getchar_timeout_us(0)) != PICO_ERROR_TIMEOUT) {
        if(character == '\n' || character == '\r') {
            line[length] = 0;
            if(too_long)
                reply("@err,long");
            else
                command(line);
            length = 0;
            too_long = false;
        } else if(length < sizeof(line) - 1) {
            line[length++] = (char)character;
        } else {
            too_long = true;
        }
    }
}

// Reads one conversion and sends it with its flag: 'T' for a DRDY timeout
// (the data is read anyway), 'G' if it came more than GAP_MS after the
// previous one. A timeout is usually late as well; it is flagged 'T' only.
// The S9705 count is taken with each conversion and sent just before it.
// The counters follow once per second.
static void sample_step(void) {
    int32_t code;
    bool ready = ads1220_read_sample(&code);
    uint32_t sample_ms = now_ms();
    uint32_t edges = s9705_count();

    char flag = '-';
    if(!ready) {
        flag = 'T';
        timeouts++;
    } else if(sample_count > 0 && sample_ms - last_sample_ms > GAP_MS) {
        flag = 'G';
        gaps++;
    }
    last_sample_ms = sample_ms;

    reply("@f,%lu,%lu", (unsigned long)sample_count, (unsigned long)edges);
    reply("@v,%lu,%ld,%c", (unsigned long)sample_count, (long)code, flag);
    sample_count++;
    if(sample_count % SAMPLES_PER_S == 0)
        reply("@s,%lu,%lu,%lu", (unsigned long)gaps, (unsigned long)timeouts, (unsigned long)dropped);
}

int main(void) {
    stdio_init_all();

    // The on-board LED is held off at all times so it adds no light or
    // switching current near the sensor
    gpio_init(LED_PIN);
    gpio_set_dir(LED_PIN, GPIO_OUT);
    gpio_put(LED_PIN, 0);

    ads1220_init();
    ads1220_powerdown();
    s9705_init();

    // Commands, then one conversion while streaming
    for(;;) {
        poll_commands();
        if(state == StateCont)
            sample_step();
        else
            sleep_ms(1);
    }
}
