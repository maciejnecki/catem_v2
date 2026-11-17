// CATEM Pico recorder: runs dark 1 -> LED -> dark 2 on the Pico 2 with the
// run core of the Flipper app, keeps a RAM copy and streams the file lines
// over USB serial to the Mac app. See SENSOR_APP.md Ch. 7.
//
// Commands (one per line):
//   state                 -> @state,<idle|cont|run|done>,d1,led,d2,<start>,n,stored,lost,continuous,k
//   start d1 led d2 k YYYY-MM-DD HH:MM:SS
//                         bracketed run, k conversions per line (1, 2, 4, 5, 10, 20)
//                         -> header, sample lines and events as file lines; @err,adc,.. on failure
//   crec k YYYY-MM-DD HH:MM:SS
//                         continuous recording (no phases) until stop
//   confirm               starts the next phase after an expiry (@err,confirm if none)
//   abort                 ends the run
//   cont / stop           continuous mode (status lines only, no file); stop also ends crec
//   sum                   -> @sum,<complete|incomplete>,lines,bytes,crc,live_bytes,live_crc
//   dump                  -> @dump,begin, the whole file from the RAM copy, @dump,end,bytes,crc
//   clear                 drops the RAM copy after a run
//   check                 -> @check,<reset regs>,<config regs>,PASS|FAIL,temp,samples,
//                            timeouts,dt_min_ms,dt_max_ms,mean_code,sd_code
// Every conversion while sampling (display only, never in the file; dropped
// if the USB buffer is full):
//   @v,<r|c>,n,code
// Once per second while sampling:
//   @s,<r|c>,phase,expired,elapsed_ms,len_s,n,gaps,timeouts,dropped,stored,lost
// All on-screen averaging is done by the Mac from the @v lines.
//
// File lines are sent only when the USB buffer has room, so a slow or absent
// Mac never delays a sample; lines not sent are counted as dropped.

#include <math.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#include "ads1220.h"
#include "pico/stdio_usb.h"
#include "pico/stdlib.h"
#include "run.h"
#include "store.h"
#include "tusb.h"

#define VERSION        "pico 1.0"
#define STORE_CAP      36000 // 12 bytes each: 432 KB, 30 min at 20 lines/s
#define CHECK_SAMPLES  20
#define SEND_TIMEOUT_US 2000000 // blocking sends (replies, dump) give up after this
#define LED_PIN        PICO_DEFAULT_LED_PIN

typedef enum { StIdle, StCont, StRun, StDone } State;
static const char* const state_names[] = {"idle", "cont", "run", "done"};

static State state;
static Run run;
static RunInfo info;
static Store store;
static StoreRec store_buf[STORE_CAP];
static uint32_t live_bytes, live_crc;

static uint32_t now_ms(void) {
    return to_ms_since_boot(get_absolute_time());
}

// Sends only if the whole line fits in the USB buffer now.
static bool send_now(const char* s, size_t len) {
    if(!stdio_usb_connected() || tud_cdc_write_available() < len) return false;
    stdio_put_string(s, (int)len, false, false);
    return true;
}

// Waits for room; used outside the sampling (replies, dump).
static bool send_wait(const char* s, size_t len) {
    uint32_t t0 = time_us_32();
    while(!send_now(s, len)) {
        if(!stdio_usb_connected() || time_us_32() - t0 > SEND_TIMEOUT_US) return false;
        sleep_us(200);
    }
    return true;
}

static void reply(const char* fmt, ...) __attribute__((format(printf, 1, 2)));
static void reply(const char* fmt, ...) {
    char buf[256];
    va_list ap;
    va_start(ap, fmt);
    int len = vsnprintf(buf, sizeof(buf) - 1, fmt, ap);
    va_end(ap);
    if(len < 0) return;
    if((size_t)len > sizeof(buf) - 2) len = sizeof(buf) - 2;
    buf[len++] = '\n';
    send_wait(buf, (size_t)len);
}

// Length of the first line of s, including its '\n'. Multi-line text (the
// header, the trailer) is sent one line at a time: the header is longer than
// the 256-byte USB buffer.
static size_t first_line(const char* s, size_t len) {
    const char* nl = memchr(s, '\n', len);
    return nl ? (size_t)(nl - s) + 1 : len;
}

// wait: true for the header and trailer, which are sent outside the sampling.
static void file_line(const char* s, size_t len, bool wait) {
    live_crc = crc32_update(live_crc, s, len);
    live_bytes += len;
    for(size_t k; len; s += k, len -= k) {
        k = first_line(s, len);
        if(!(wait ? send_wait(s, k) : send_now(s, k))) info.dropped++;
    }
}

static void record(const RunRec* rec) {
    char buf[96];
    store_add(&store, rec);
    int len = run_format_rec(buf, sizeof(buf), rec);
    file_line(buf, (size_t)len, false);
}

static void send_status(void) {
    char buf[160];
    int len = snprintf(
        buf,
        sizeof(buf),
        "@s,%c,%s,%d,%lu,%lu,%lu,%lu,%lu,%lu,%lu,%lu\n",
        state == StRun ? 'r' : 'c',
        run_phase_name(run.phase),
        run.expired,
        (unsigned long)run_phase_elapsed_ms(&run),
        (unsigned long)run_phase_length_s(&run),
        (unsigned long)run.n,
        (unsigned long)run.gaps,
        (unsigned long)run.timeouts,
        (unsigned long)info.dropped,
        (unsigned long)store.count,
        (unsigned long)store.lost);
    send_now(buf, (size_t)len);
}

// One conversion for the Mac's display, sent after the file lines so they
// keep priority for the USB buffer.
static void send_sample(uint32_t n, int32_t code) {
    char buf[40];
    int len = snprintf(buf, sizeof(buf), "@v,%c,%lu,%ld\n", state == StRun ? 'r' : 'c', (unsigned long)n, (long)code);
    send_now(buf, (size_t)len);
}

typedef struct {
    uint32_t lines, bytes, crc;
    bool send, ok;
} Render;

static void render_line(const char* s, size_t len, void* ctx) {
    Render* r = ctx;
    for(size_t i = 0; i < len; i++)
        r->lines += s[i] == '\n';
    r->bytes += len;
    r->crc = crc32_update(r->crc, s, len);
    for(size_t k; r->send && r->ok && len; s += k, len -= k) {
        k = first_line(s, len);
        r->ok = send_wait(s, k);
    }
}

static void send_sum(void) {
    Render r = {0};
    store_render(&store, &run, &info, render_line, &r);
    reply(
        "@sum,%s,%lu,%lu,%08lx,%lu,%08lx",
        store.lost ? "incomplete" : "complete",
        (unsigned long)r.lines,
        (unsigned long)r.bytes,
        (unsigned long)r.crc,
        (unsigned long)live_bytes,
        (unsigned long)live_crc);
}

static void send_dump(void) {
    Render r = {.send = true, .ok = true};
    reply("@dump,begin");
    store_render(&store, &run, &info, render_line, &r);
    if(r.ok)
        reply("@dump,end,%lu,%08lx", (unsigned long)r.bytes, (unsigned long)r.crc);
    else
        reply("@dump,fail");
}

static void end_run(bool aborted) {
    info.temp_end_c = ads1220_read_temp();
    ads1220_powerdown();
    info.aborted = aborted;
    char buf[256];
    int len = run_format_trailer(buf, sizeof(buf), &run, &info);
    file_line(buf, (size_t)len, true);
    state = StDone;
    send_sum();
}

// Sets up the ADC for a run or continuous mode; false and @err on failure.
static bool adc_start(void) {
    info.regs_ok = ads1220_setup(info.regs);
    if(info.regs_ok) return true;
    ads1220_powerdown();
    reply(
        "@err,adc,%02X %02X %02X %02X",
        info.regs[0],
        info.regs[1],
        info.regs[2],
        info.regs[3]);
    return false;
}

static bool valid_per_line(unsigned k) {
    return k == 1 || k == 2 || k == 4 || k == 5 || k == 10 || k == 20;
}

// Starts a bracketed run (continuous false) or a continuous recording.
static void begin_recording(const RunConfig* cfg, bool continuous, const unsigned dt[6]) {
    run_init(&run, cfg, continuous);
    store_init(&store, store_buf, STORE_CAP);
    memset(&info, 0, sizeof(info));
    info.version = VERSION;
    info.year = (uint16_t)dt[0];
    info.month = (uint8_t)dt[1];
    info.day = (uint8_t)dt[2];
    info.hour = (uint8_t)dt[3];
    info.minute = (uint8_t)dt[4];
    info.second = (uint8_t)dt[5];
    if(!adc_start()) return;
    info.temp_start_c = ads1220_read_temp();

    live_bytes = 0;
    live_crc = 0;
    char buf[512];
    int len = run_format_header(buf, sizeof(buf), &run, &info);
    file_line(buf, (size_t)len, true);
    state = StRun;
}

static void cmd_start(const char* args) {
    unsigned d1, led, d2, k, dt[6];
    if(sscanf(args, "%u %u %u %u %u-%u-%u %u:%u:%u", &d1, &led, &d2, &k, &dt[0], &dt[1], &dt[2], &dt[3],
              &dt[4], &dt[5]) != 10 ||
       !d1 || !led || !d2 || !valid_per_line(k)) {
        reply("@err,args");
        return;
    }
    RunConfig cfg = {.dark1_s = d1, .led_s = led, .dark2_s = d2, .per_line = k};
    begin_recording(&cfg, false, dt);
}

static void cmd_crec(const char* args) {
    unsigned k, dt[6];
    if(sscanf(args, "%u %u-%u-%u %u:%u:%u", &k, &dt[0], &dt[1], &dt[2], &dt[3], &dt[4], &dt[5]) != 7 ||
       !valid_per_line(k)) {
        reply("@err,args");
        return;
    }
    RunConfig cfg = {.per_line = k};
    begin_recording(&cfg, true, dt);
}

static void cmd_cont(void) {
    RunConfig cfg = {0};
    run_init(&run, &cfg, true);
    memset(&info, 0, sizeof(info));
    if(!adc_start()) return;
    reply("@temp,%.2f", (double)ads1220_read_temp());
    state = StCont;
}

static void cmd_check(void) {
    uint8_t r0[4], r1[4];
    ads1220_reset_readback(r0);
    bool ok = ads1220_setup(r1);
    float temp = ads1220_read_temp();

    int timeouts = 0;
    uint32_t dt_min = UINT32_MAX, dt_max = 0, last = 0;
    double sum = 0, sum2 = 0;
    for(int i = 0; i < CHECK_SAMPLES; i++) {
        int32_t c;
        if(!ads1220_read_sample(&c)) timeouts++;
        uint32_t t = time_us_32();
        if(i > 0) {
            uint32_t dt = (t - last + 500) / 1000;
            if(dt < dt_min) dt_min = dt;
            if(dt > dt_max) dt_max = dt;
        }
        last = t;
        sum += c;
        sum2 += (double)c * c;
    }
    ads1220_powerdown();
    double mean = sum / CHECK_SAMPLES;
    double var = sum2 / CHECK_SAMPLES - mean * mean;
    reply(
        "@check,%02X %02X %02X %02X,%02X %02X %02X %02X,%s,%.2f,%d,%d,%lu,%lu,%.1f,%.1f",
        r0[0], r0[1], r0[2], r0[3],
        r1[0], r1[1], r1[2], r1[3],
        ok ? "PASS" : "FAIL",
        (double)temp,
        CHECK_SAMPLES,
        timeouts,
        (unsigned long)dt_min,
        (unsigned long)dt_max,
        mean,
        var > 0 ? sqrt(var) : (double)0);
}

static void command(const char* line) {
    RunRec rec[2];
    if(strcmp(line, "state") == 0) {
        reply(
            "@state,%s,%lu,%lu,%lu,%04u-%02u-%02u %02u:%02u:%02u,%lu,%lu,%lu,%d,%lu",
            state_names[state],
            (unsigned long)run.cfg.dark1_s,
            (unsigned long)run.cfg.led_s,
            (unsigned long)run.cfg.dark2_s,
            info.year, info.month, info.day, info.hour, info.minute, info.second,
            (unsigned long)run.n,
            (unsigned long)store.count,
            (unsigned long)store.lost,
            run.continuous,
            (unsigned long)run.cfg.per_line);
    } else if(strncmp(line, "start ", 6) == 0) {
        if(state == StIdle)
            cmd_start(line + 6);
        else
            reply("@err,busy,%s", state_names[state]);
    } else if(strncmp(line, "crec ", 5) == 0) {
        if(state == StIdle)
            cmd_crec(line + 5);
        else
            reply("@err,busy,%s", state_names[state]);
    } else if(strcmp(line, "confirm") == 0) {
        size_t k = state == StRun ? run_confirm(&run, now_ms(), rec) : 0;
        for(size_t i = 0; i < k; i++)
            record(&rec[i]);
        if(k == 0) reply("@err,confirm");
    } else if(strcmp(line, "abort") == 0) {
        if(state == StRun) {
            size_t k = run_abort(&run, now_ms(), rec);
            for(size_t i = 0; i < k; i++)
                record(&rec[i]);
            end_run(true);
        }
    } else if(strcmp(line, "cont") == 0) {
        if(state == StIdle)
            cmd_cont();
        else
            reply("@err,busy,%s", state_names[state]);
    } else if(strcmp(line, "stop") == 0) {
        if(state == StCont) {
            ads1220_powerdown();
            state = StIdle;
        } else if(state == StRun && run.continuous) {
            if(run_stop(&run, rec)) record(&rec[0]);
            end_run(false);
        }
    } else if(strcmp(line, "sum") == 0 || strcmp(line, "dump") == 0) {
        if(state != StDone)
            reply("@err,busy,%s", state_names[state]);
        else if(line[0] == 's')
            send_sum();
        else
            send_dump();
    } else if(strcmp(line, "clear") == 0) {
        if(state == StDone) {
            store_init(&store, store_buf, STORE_CAP);
            state = StIdle;
        }
        reply("@ok,clear");
    } else if(strcmp(line, "check") == 0) {
        if(state == StIdle)
            cmd_check();
        else
            reply("@err,busy,%s", state_names[state]);
    } else if(line[0]) {
        reply("@err,unknown");
    }
}

static void poll_commands(void) {
    static char buf[96];
    static size_t len;
    int c;
    while((c = getchar_timeout_us(0)) != PICO_ERROR_TIMEOUT) {
        if(c == '\n' || c == '\r') {
            buf[len] = 0;
            command(buf);
            len = 0;
        } else if(len < sizeof(buf) - 1) {
            buf[len++] = (char)c;
        }
    }
}

static void sample_step(void) {
    int32_t code;
    bool ok = ads1220_read_sample(&code);
    RunRec out[2];
    size_t k = run_sample(&run, now_ms(), code, ok, out);
    if(state == StRun)
        for(size_t i = 0; i < k; i++)
            record(&out[i]);
    send_sample(run.n - 1, code);
    if(run.sec_n == 0) send_status(); // a second just completed
    if(state == StRun && run.phase == RunPhaseDone) end_run(false);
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

    for(;;) {
        poll_commands();
        if(state == StRun || state == StCont)
            sample_step();
        else
            sleep_ms(1);
    }
}
