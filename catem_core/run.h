// CATEM sensor app: run core. Plain C, no platform calls, so the ESP32 app can
// reuse it. See SENSOR_APP.md Ch. 2 and 3.
//
// A run is dark 1 -> LED -> dark 2. Each phase has a set length; when it is
// reached the phase is "expired" and keeps recording until the user confirms
// (dark 1 and LED) or the run ends (dark 2). The caller feeds every ADC sample
// to run_sample() and writes the returned records to the file unchanged.
//
// With per_line > 1 each sample line is the mean of per_line conversions
// (SENSOR_APP.md Ch. 10). Lines are aligned to n / per_line, and closed early
// at a phase change and at the end of the run, so a line never spans a phase.

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define RUN_SPS       20
#define RUN_GAP_MS    75 // a sample later than this after the previous one is flagged 'G'
#define RUN_TRACE_LEN 126 // graph points, the graph width

// Board constants, for the header and the on-screen fA only. The file holds raw codes.
#define RUN_VREF_V      2.998 // REF3030E at TP3 (Bring-up Ch. 3)
#define RUN_RF_OHM      10e9 // Rf1 nominal (Bring-up Ch. 6)
#define RUN_LSB_UV      (RUN_VREF_V / 8388608.0 * 1e6)
#define RUN_FA_PER_CODE (RUN_LSB_UV * 1e9 / RUN_RF_OHM)

typedef enum {
    RunPhaseDark1,
    RunPhaseLed,
    RunPhaseDark2,
    RunPhaseDone,
    RunPhaseCont, // continuous mode, no phases
} RunPhase;

typedef struct {
    uint32_t dark1_s;
    uint32_t led_s;
    uint32_t dark2_s;
    uint32_t per_line; // conversions per sample line: 1 (or 0) = raw, else 2, 4, 5, 10 or 20
} RunConfig;

typedef enum {
    RunRecSample,
    RunRecEvent,
} RunRecType;

typedef enum {
    RunEventNone,
    RunEventExpired, // phase reached its set length
    RunEventConfirmed, // user confirmed, phase starts
    RunEventAborted,
} RunEvent;

// One line of the CSV data stream
typedef struct {
    uint8_t type; // RunRecType
    uint8_t phase; // RunPhase of the sample; for events, the phase concerned
    uint8_t event; // RunEvent, events only
    char flag; // '-' normal, 'T' DRDY timeout, 'G' gap (block lines: any in the block, T first)
    uint8_t count; // 0: raw sample line; else a block line of count conversions
    uint32_t n; // sample number (block lines: of the first); for events, the number of the next sample
    uint32_t t_ms; // block lines: time of the first conversion
    int32_t code; // samples only; block lines: the sum of the codes
} RunRec;

// Graph of block means (in ADC codes), oldest point first
typedef struct {
    float v[RUN_TRACE_LEN];
    size_t count;
    uint32_t per_point; // samples per point
    bool scroll; // true: drop the oldest point when full; false: halve the resolution
    int64_t acc;
    uint32_t acc_n;
    size_t marks[2]; // point index where the LED and dark 2 phases start
    size_t mark_count;
} RunTrace;

// 1 s means of a run (in ADC codes), for the review screen. Second i is the
// mean of samples 20i .. 20i + 19. The buffer is supplied by the caller.
typedef struct {
    float* v;
    size_t cap;
    size_t count;
    uint32_t lost; // seconds not kept because the buffer was full
    size_t marks[2]; // second in which the LED and dark 2 phases start
    size_t mark_count;
} RunHistory;

typedef struct {
    RunConfig cfg;
    bool continuous; // no phases, no expiry
    RunPhase phase;
    bool expired;
    uint32_t phase_start_ms;
    uint32_t n; // samples so far
    uint32_t gaps;
    uint32_t timeouts;
    uint32_t last_t_ms;
    int64_t sec_acc; // 1 s mean, for the on-screen value
    uint32_t sec_n;
    float sec_mean;
    bool have_sec_mean;
    RunTrace trace;
    RunHistory hist;
    RunRec blk; // block line being filled (per_line > 1); blk.count conversions so far
} Run;

// Everything the header and trailer need besides the Run itself
typedef struct {
    const char* version;
    uint16_t year;
    uint8_t month, day, hour, minute, second;
    uint8_t regs[4];
    bool regs_ok;
    float temp_start_c;
    float temp_end_c;
    bool aborted;
    uint32_t dropped; // records the writer never received
} RunInfo;

void run_init(Run* run, const RunConfig* cfg, bool continuous);

// Keeps the 1 s means in buf (cap entries) from now on. Call after run_init.
void run_set_history(Run* run, float* buf, size_t cap);

// Means of spp seconds per pixel, starting at second start_s, into out[0 .. max_px).
// Returns the number of pixels filled; the last one may average fewer seconds.
size_t run_history_window(
    const RunHistory* hist,
    size_t start_s,
    uint32_t spp,
    float* out,
    size_t max_px);

// Feeds one ADC sample at time t_ms. Fills out[] with, in order: the sample
// line (raw, or a block line when this sample completes one), then, if the
// phase timer ran out on this sample, the expiry event (preceded by the
// partial block line at the dark 2 expiry). Returns the number filled (0-2).
// Must not be called after the phase is RunPhaseDone, which follows the
// dark 2 expiry.
size_t run_sample(Run* run, uint32_t t_ms, int32_t code, bool drdy_ok, RunRec out[2]);

// User confirmation at t_ms. If dark 1 or LED has expired, starts the next
// phase and returns the records filled: a block line closed early, if any,
// then the event. Returns 0 if there is nothing to confirm.
size_t run_confirm(Run* run, uint32_t t_ms, RunRec out[2]);

// Abort at t_ms: a block line closed early, if any, then the event. Returns
// the number of records filled and sets the phase to RunPhaseDone.
size_t run_abort(Run* run, uint32_t t_ms, RunRec out[2]);

// Ends a continuous recording: the block line closed early, if any (0 or 1).
size_t run_stop(Run* run, RunRec out[1]);

// Elapsed time in the current phase, from the last sample
uint32_t run_phase_elapsed_ms(const Run* run);
uint32_t run_phase_length_s(const Run* run);
const char* run_phase_name(RunPhase phase);

// CSV formatting. Each returns the length written (as snprintf).
int run_format_rec(char* buf, size_t size, const RunRec* rec);
int run_format_header(char* buf, size_t size, const Run* run, const RunInfo* info);
int run_format_trailer(char* buf, size_t size, const Run* run, const RunInfo* info);
