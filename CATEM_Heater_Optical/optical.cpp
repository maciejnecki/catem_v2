// Optical acquisition task: port of esp_firmware/main/main.c (2.0.0). The
// streaming loop, the line formats, the counters and check are unchanged;
// what changed is around them:
//   - it runs as its own FreeRTOS task next to the heater's loop();
//   - its commands come from the input task (io.cpp) through a queue, and its
//     lines go out through io_send() to USB, UART and BLE at once;
//   - 'stop' belongs to the heater now: the optical stream stops with 'ostop';
//   - the MAX31865 belongs to the heater: @rtd and @check report the
//     heater's latest reading (rtd_publish) instead of reading the chip;
//   - the heater's 'cycle' starts and ends the stream (optical_cycle_*).
//
// Commands (one per line):
//   state   -> @state,<idle|cont>,<version>
//   cont    -> @temp,<C>, then streaming; if the ADC setup fails, @err,adc,<regs>
//              (no @temp) and streaming without the light detector (flag X)
//   ostop   ends streaming (no reply); during a cycle -> @err,busy,cycle
//   temp    -> @temp,<C> while streaming: one conversion of the ADC's
//              temperature sensor, so the next sample comes late (flag G);
//              @err,idle when not streaming, @err,noadc without the light
//              detector (as esp_firmware 2.2.0)
//   check   -> @check,<reset regs>,<config regs>,PASS|FAIL,temp,samples,
//              timeouts,dt_min_ms,dt_max_ms,mean_code,sd_code,rtd_C,rtd_fault,
//              s9705_hz (S9705 edges over the 20 conversions)
// Errors: @err,busy,<state> (cont or check while streaming).
//
// While streaming:
//   @rtd,n,temp_C,fault        every RTD_EVERY_SAMPLES, before the @v of sample n;
//                              fault is the MAX31865 status in hex, 00 = none,
//                              FF = no valid heater reading in the last 10 s
//   @f,n,count                 every conversion, before its @v: S9705 rising edges
//                              since cont, a 32-bit total that wraps (s9705.h)
//   @v,n,code,flag             every conversion; flag - normal, T DRDY timeout, G gap,
//                              X no light detector (code 0, not a reading)
//   @s,gaps,timeouts,dropped   once per second
//
// While streaming, a line is sent only if there is room for all of it, so a
// slow or absent host never delays a sample; lines not sent are counted as
// dropped.
#include "optical.h"

#include <Arduino.h>
#include <math.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#include "ads1220.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include "freertos/task.h"
#include "io.h"
#include "s9705.h"

#define SAMPLES_PER_S 20

// A conversion later than this after the previous one is flagged 'G'
#define GAP_MS 75

// The RTD is reported every 10 s
#define RTD_EVERY_SAMPLES (10 * SAMPLES_PER_S)

// A heater reading older than this is reported with fault FF
#define RTD_STALE_MS 10000

// Sample period without the light detector: its 20 SPS cadence
#define SAMPLE_PERIOD_US (1000000 / SAMPLES_PER_S)

// Conversions taken by check
#define CHECK_SAMPLES 20

// Above the heater's loop task (1), the input (2) and output (3) tasks
#define TASK_PRIORITY 5
#define TASK_STACK    6144

typedef enum { StateIdle, StateCont } State;
static const char* const state_names[] = {"idle", "cont"};

typedef enum { CmdState, CmdCont, CmdStop, CmdTemp, CmdCheck, CmdCycleStart, CmdCycleEnd } CommandKind;

typedef struct {
    CommandKind kind;
    char reason[24];
} Command;

static QueueHandle_t commands;
static volatile int pending_starts;
static volatile bool cycle_active;

// Streaming state and its counters, reset by cont
static volatile State state;
static uint32_t sample_count, gaps, timeouts, last_sample_ms;

// Whether the light detector's ADC set up at cont; without it the samples
// are timed by next_sample_us
static bool adc_present;
static int64_t next_sample_us;

// The heater's latest RTD reading
static portMUX_TYPE rtd_lock = portMUX_INITIALIZER_UNLOCKED;
static float rtd_temp_c;
static uint8_t rtd_fault = 0xFF;
static uint32_t rtd_valid_ms;
static bool rtd_any;

void rtd_publish(float temp_c, uint8_t fault, bool valid) {
    portENTER_CRITICAL(&rtd_lock);
    if(valid) {
        rtd_temp_c = temp_c;
        rtd_fault = 0;
        rtd_valid_ms = millis();
        rtd_any = true;
    } else {
        rtd_fault = fault ? fault : 0xFF;
    }
    portEXIT_CRITICAL(&rtd_lock);
}

// The last valid temperature, with the last fault status; FF if there is no
// valid reading from the last RTD_STALE_MS.
static float rtd_read(uint8_t* fault) {
    portENTER_CRITICAL(&rtd_lock);
    float temp_c = rtd_temp_c;
    uint8_t status = rtd_fault;
    bool stale = !rtd_any || millis() - rtd_valid_ms > RTD_STALE_MS;
    portEXIT_CRITICAL(&rtd_lock);
    if(stale && status == 0) status = 0xFF;
    *fault = status;
    return temp_c;
}

static uint32_t now_ms(void) {
    return (uint32_t)(esp_timer_get_time() / 1000);
}

// Formats and queues one line. While streaming it is a stream line, sent
// now or counted as dropped.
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
    io_send(line, (size_t)length, state == StateCont);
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
    io_dropped_reset();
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

// Reads the board temperature while streaming (esp_firmware 2.2.0): the
// ADC converts its temperature sensor once and goes back to the light
// detector, so the next sample comes late and is flagged G.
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
// and noise, with the S9705 frequency over them; then the heater's latest
// RTD reading. The ADC is powered down afterwards.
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

    uint8_t rtd_status;
    float rtd_temp = rtd_read(&rtd_status);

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
        rtd_status,
        edges / edges_seconds);
}

// Runs one queued command.
static void run(const Command* command) {
    switch(command->kind) {
    case CmdState:
        reply("@state,%s,%s", state_names[state], OPTICAL_VERSION);
        break;
    case CmdStop:
        if(cycle_active)
            reply("@err,busy,cycle");
        else
            cmd_stop();
        break;
    case CmdCont:
        if(state != StateIdle)
            reply("@err,busy,%s", state_names[state]);
        else
            cmd_cont();
        break;
    case CmdTemp:
        cmd_temp();
        break;
    case CmdCheck:
        if(state != StateIdle)
            reply("@err,busy,%s", state_names[state]);
        else
            cmd_check();
        break;
    case CmdCycleStart:
        if(state == StateIdle) cmd_cont();
        break;
    case CmdCycleEnd:
        cmd_stop();
        reply("@cycle,end,%s", command->reason);
        break;
    }
    if(command->kind == CmdCont || command->kind == CmdCycleStart)
        __atomic_fetch_sub(&pending_starts, 1, __ATOMIC_RELAXED);
}

// Reads one conversion and sends it with its flag: 'T' for a DRDY timeout
// (the data is read anyway), 'G' if it came more than GAP_MS after the
// previous one. A timeout is usually late as well; it is flagged 'T' only.
// Without the light detector the sample is only a time step, flagged 'X'.
// Every RTD_EVERY_SAMPLES the heater's latest RTD reading is sent ahead of
// the conversion. The S9705 count is taken with each conversion and sent
// just before it. The counters follow once per second.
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
        uint8_t rtd_status;
        float rtd_temp = rtd_read(&rtd_status);
        reply("@rtd,%lu,%.2f,%02X", (unsigned long)sample_count, (double)rtd_temp, rtd_status);
    }

    reply("@f,%lu,%lu", (unsigned long)sample_count, (unsigned long)edges);
    reply("@v,%lu,%ld,%c", (unsigned long)sample_count, (long)code, flag);
    sample_count++;
    if(sample_count % SAMPLES_PER_S == 0)
        reply("@s,%lu,%lu,%lu", (unsigned long)gaps, (unsigned long)timeouts, (unsigned long)io_dropped());
}

// Commands, then one conversion while streaming; idle, it sleeps until the
// next command.
static void optical_task(void* parameter) {
    (void)parameter;
    for(;;) {
        Command command;
        while(xQueueReceive(commands, &command, 0) == pdTRUE)
            run(&command);
        if(state == StateCont) {
            sample_step();
        } else if(xQueueReceive(commands, &command, portMAX_DELAY) == pdTRUE) {
            run(&command);
        }
    }
}

static void enqueue(CommandKind kind, const char* reason) {
    Command command;
    command.kind = kind;
    snprintf(command.reason, sizeof(command.reason), "%s", reason ? reason : "");
    if(kind == CmdCont || kind == CmdCycleStart) __atomic_fetch_add(&pending_starts, 1, __ATOMIC_RELAXED);
    xQueueSend(commands, &command, portMAX_DELAY);
}

void optical_begin(void) {
    // The RTD is the heater's; the S9705 counts from here on
    s9705_init();
    ads1220_powerdown();
    commands = xQueueCreate(8, sizeof(Command));
    xTaskCreate(optical_task, "optical", TASK_STACK, NULL, TASK_PRIORITY, NULL);
}

bool optical_command(const char* line) {
    if(strcmp(line, "state") == 0)
        enqueue(CmdState, NULL);
    else if(strcmp(line, "cont") == 0)
        enqueue(CmdCont, NULL);
    else if(strcmp(line, "ostop") == 0)
        enqueue(CmdStop, NULL);
    else if(strcmp(line, "check") == 0)
        enqueue(CmdCheck, NULL);
    else if(strcmp(line, "temp") == 0)
        enqueue(CmdTemp, NULL);
    else
        return false;
    return true;
}

bool optical_streaming(void) {
    return state == StateCont || pending_starts > 0;
}

void optical_cycle_start(void) {
    cycle_active = true;
    enqueue(CmdCycleStart, NULL);
}

void optical_cycle_end(const char* reason) {
    cycle_active = false;
    enqueue(CmdCycleEnd, reason);
}
