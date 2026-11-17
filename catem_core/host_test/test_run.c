// Host unit tests for run.c. Build and run with run_tests.sh.

#include <stdio.h>
#include <string.h>

#include "../run.h"

static int failures;

#define CHECK(cond)                                                     \
    do {                                                                \
        if(!(cond)) {                                                   \
            printf("FAIL %s:%d: %s\n", __FILE__, __LINE__, #cond);      \
            failures++;                                                 \
        }                                                               \
    } while(0)

#define CHECK_STR(got, want)                                                    \
    do {                                                                        \
        if(strcmp((got), (want)) != 0) {                                        \
            printf("FAIL %s:%d:\n  got:  \"%s\"\n  want: \"%s\"\n", __FILE__,   \
                   __LINE__, (got), (want));                                    \
            failures++;                                                         \
        }                                                                       \
    } while(0)

static const RunConfig cfg_short = {.dark1_s = 1, .led_s = 2, .dark2_s = 1};

// Feeds one sample 50 ms after *t; returns the number of records filled.
static size_t feed(Run* run, uint32_t* t, int32_t code, RunRec out[2]) {
    *t += 50;
    return run_sample(run, *t, code, true, out);
}

static void test_sample_record_and_flags(void) {
    Run run;
    RunRec out[2];
    run_init(&run, &cfg_short, false);

    CHECK(run_sample(&run, 1000, -950, true, out) == 1);
    CHECK(out[0].type == RunRecSample);
    CHECK(out[0].n == 0);
    CHECK(out[0].t_ms == 1000);
    CHECK(out[0].code == -950);
    CHECK(out[0].phase == RunPhaseDark1);
    CHECK(out[0].flag == '-');

    run_sample(&run, 1050, 0, false, out);
    CHECK(out[0].flag == 'T');
    CHECK(out[0].n == 1);

    run_sample(&run, 1126, 0, true, out); // 76 ms later
    CHECK(out[0].flag == 'G');
    run_sample(&run, 1201, 0, true, out); // 75 ms is not a gap
    CHECK(out[0].flag == '-');

    CHECK(run.timeouts == 1);
    CHECK(run.gaps == 1);
    CHECK(run.n == 4);
}

static void test_phase_sequence(void) {
    Run run;
    RunRec out[2], ev[2];
    uint32_t t = 0;
    run_init(&run, &cfg_short, false);

    // Dark 1 starts at the first sample (t = 50) and expires at t = 1050.
    size_t k = 0;
    while(k != 2) k = feed(&run, &t, 0, out);
    CHECK(t == 1050);
    CHECK(out[0].phase == RunPhaseDark1);
    CHECK(out[1].type == RunRecEvent);
    CHECK(out[1].event == RunEventExpired);
    CHECK(out[1].phase == RunPhaseDark1);
    CHECK(out[1].n == run.n);
    CHECK(run.expired);

    // Overrun: dark 1 keeps recording while the prompt waits, with no repeat event.
    for(int i = 0; i < 10; i++) CHECK(feed(&run, &t, 0, out) == 1);
    CHECK(out[0].phase == RunPhaseDark1);

    // Confirm at t + 20: the LED phase starts there, on the next sample.
    uint32_t n_before = run.n;
    CHECK(run_confirm(&run, t + 20, ev));
    CHECK(ev[0].type == RunRecEvent && ev[0].event == RunEventConfirmed);
    CHECK(ev[0].phase == RunPhaseLed);
    CHECK(ev[0].n == n_before);
    CHECK(ev[0].t_ms == t + 20);
    CHECK(!run.expired);
    CHECK(!run_confirm(&run, t + 30, ev)); // nothing to confirm

    uint32_t led_start = t + 20;
    k = 0;
    while(k != 2) k = feed(&run, &t, 0, out);
    CHECK(t - led_start >= 2000 && t - led_start < 2050);
    CHECK(out[0].phase == RunPhaseLed);
    CHECK(out[1].event == RunEventExpired && out[1].phase == RunPhaseLed);

    CHECK(run_confirm(&run, t, ev));
    CHECK(ev[0].phase == RunPhaseDark2);

    // Dark 2 ends the run on expiry, without a confirmation.
    k = 0;
    while(k != 2) k = feed(&run, &t, 0, out);
    CHECK(out[0].phase == RunPhaseDark2);
    CHECK(out[1].event == RunEventExpired && out[1].phase == RunPhaseDark2);
    CHECK(run.phase == RunPhaseDone);
    CHECK(!run_confirm(&run, t, ev));
}

static void test_confirm_before_expiry_is_ignored(void) {
    Run run;
    RunRec out[2], ev[2];
    run_init(&run, &cfg_short, false);
    run_sample(&run, 100, 0, true, out);
    CHECK(!run_confirm(&run, 200, ev));
    CHECK(run.phase == RunPhaseDark1);
}

static void test_abort(void) {
    Run run;
    RunRec out[2], ev[2];
    run_init(&run, &cfg_short, false);
    run_sample(&run, 100, 0, true, out);
    run_abort(&run, 130, ev);
    CHECK(ev[0].type == RunRecEvent && ev[0].event == RunEventAborted);
    CHECK(ev[0].n == 1 && ev[0].t_ms == 130);
    CHECK(run.phase == RunPhaseDone);
}

static void test_continuous_never_expires(void) {
    Run run;
    RunRec out[2];
    uint32_t t = 0;
    run_init(&run, &cfg_short, true);
    for(int i = 0; i < 2000; i++) CHECK(feed(&run, &t, 0, out) == 1);
    CHECK(!run.expired);
}

static void test_one_second_mean(void) {
    Run run;
    RunRec out[2];
    uint32_t t = 0;
    run_init(&run, &cfg_short, true);
    for(int i = 0; i < RUN_SPS - 1; i++) feed(&run, &t, i, out);
    CHECK(!run.have_sec_mean);
    feed(&run, &t, RUN_SPS - 1, out);
    CHECK(run.have_sec_mean);
    CHECK(run.sec_mean == 9.5f); // mean of 0..19
}

static void test_run_trace_fits_and_compacts(void) {
    // 60 + 600 + 60 s = 14400 samples -> ceil(14400 / 126) = 115 per point
    const RunConfig cfg = {60, 600, 60, 1};
    Run run;
    RunRec out[2];
    uint32_t t = 0;
    run_init(&run, &cfg, false);
    CHECK(run.trace.per_point == 115);
    CHECK(!run.trace.scroll);

    for(uint32_t i = 0; i < 115; i++) feed(&run, &t, 7, out);
    CHECK(run.trace.count == 1);
    CHECK(run.trace.v[0] == 7.0f);

    // Fill the graph with points of value = point index, then one more point.
    run_init(&run, &cfg, false);
    t = 0;
    for(uint32_t p = 0; p < RUN_TRACE_LEN; p++)
        for(uint32_t i = 0; i < 115; i++) feed(&run, &t, (int32_t)p, out);
    CHECK(run.trace.count == RUN_TRACE_LEN);
    for(uint32_t i = 0; i < 115; i++) feed(&run, &t, 1000, out);
    // Pairs averaged: 63 points, then the new point at double resolution is still accumulating.
    CHECK(run.trace.count == RUN_TRACE_LEN / 2);
    CHECK(run.trace.per_point == 230);
    CHECK(run.trace.v[0] == 0.5f);
    CHECK(run.trace.v[62] == 124.5f);
    CHECK(run.trace.acc_n == 115);
    for(uint32_t i = 0; i < 115; i++) feed(&run, &t, 1000, out);
    CHECK(run.trace.count == RUN_TRACE_LEN / 2 + 1);
    CHECK(run.trace.v[63] == 1000.0f);
}

static void test_trace_marks(void) {
    Run run;
    RunRec out[2], ev[2];
    uint32_t t = 0;
    run_init(&run, &cfg_short, false); // 80 samples -> 1 per point
    size_t k = 0;
    while(k != 2) k = feed(&run, &t, 0, out);
    run_confirm(&run, t, ev);
    CHECK(run.trace.mark_count == 1);
    CHECK(run.trace.marks[0] == run.trace.count);
}

static void test_continuous_trace_scrolls(void) {
    Run run;
    RunRec out[2];
    uint32_t t = 0;
    run_init(&run, &cfg_short, true);
    CHECK(run.trace.scroll);
    CHECK(run.trace.per_point == RUN_SPS);
    for(uint32_t p = 0; p < RUN_TRACE_LEN + 5; p++)
        for(uint32_t i = 0; i < RUN_SPS; i++) feed(&run, &t, (int32_t)p, out);
    CHECK(run.trace.count == RUN_TRACE_LEN);
    CHECK(run.trace.v[0] == 5.0f);
    CHECK(run.trace.v[RUN_TRACE_LEN - 1] == (float)(RUN_TRACE_LEN + 4));
}

static void test_format_records(void) {
    char buf[96];
    RunRec s = {.type = RunRecSample, .phase = RunPhaseLed, .flag = '-', .n = 12, .t_ms = 34567, .code = -951};
    run_format_rec(buf, sizeof(buf), &s);
    CHECK_STR(buf, "12,34567,-951,L,-\n");

    RunRec e = {.type = RunRecEvent, .event = RunEventExpired, .phase = RunPhaseDark1, .n = 1200, .t_ms = 61000};
    run_format_rec(buf, sizeof(buf), &e);
    CHECK_STR(buf, "# event,1200,61000,D1 expired\n");
    e.event = RunEventConfirmed;
    e.phase = RunPhaseLed;
    run_format_rec(buf, sizeof(buf), &e);
    CHECK_STR(buf, "# event,1200,61000,confirmed L start\n");
    e.event = RunEventAborted;
    run_format_rec(buf, sizeof(buf), &e);
    CHECK_STR(buf, "# event,1200,61000,aborted\n");
}

static void test_format_header_trailer(void) {
    char buf[512];
    const RunConfig cfg = {60, 600, 60, 1};
    RunInfo info = {
        .version = "1.0",
        .year = 2026, .month = 10, .day = 26, .hour = 9, .minute = 5, .second = 3,
        .regs = {0x01, 0x04, 0x50, 0x02},
        .regs_ok = true,
        .temp_start_c = 24.1875f,
        .temp_end_c = 24.3125f,
        .dropped = 0,
    };
    Run run;
    run_init(&run, &cfg, false);
    run_format_header(buf, sizeof(buf), &run, &info);
    CHECK_STR(buf,
              "# CATEM sensor app 1.0\n"
              "# start,2026-10-26 09:05:03\n"
              "# phases_s,dark1=60,led=600,dark2=60\n"
              "# vref_V,2.998\n"
              "# rf_Gohm,10.0\n"
              "# lsb_uV,0.357389\n"
              "# adc_regs,01 04 50 02,PASS\n"
              "# temp_start_C,24.19\n"
              "n,t_ms,code,phase,flag\n");

    // Block lines and continuous mode (Ch. 10)
    const RunConfig cfg4 = {60, 600, 60, 4};
    run_init(&run, &cfg4, false);
    run_format_header(buf, sizeof(buf), &run, &info);
    CHECK(strstr(buf, "# phases_s,dark1=60,led=600,dark2=60\n# avg_samples_per_line,4\n# vref_V") != NULL);
    CHECK(strstr(buf, "\nn,t_ms,mean_code,count,phase,flag\n") != NULL);
    run_init(&run, &cfg, true);
    run_format_header(buf, sizeof(buf), &run, &info);
    CHECK(strstr(buf, "# phases_s,continuous\n# vref_V") != NULL);
    CHECK(strstr(buf, "\nn,t_ms,code,phase,flag\n") != NULL);

    run_init(&run, &cfg, false);
    run.n = 14444;
    run.gaps = 1;
    run.timeouts = 2;
    info.dropped = 3;
    run_format_trailer(buf, sizeof(buf), &run, &info);
    CHECK_STR(buf,
              "# end,complete\n"
              "# temp_end_C,24.31\n"
              "# samples,14444\n"
              "# gaps,1\n"
              "# timeouts,2\n"
              "# dropped,3\n");
    info.aborted = true;
    run_format_trailer(buf, sizeof(buf), &run, &info);
    CHECK(strncmp(buf, "# end,aborted\n", 14) == 0);
}

static void test_history(void) {
    Run run;
    RunRec out[2], ev[2];
    float buf[4];
    uint32_t t = 0;
    run_init(&run, &cfg_short, false);
    run_set_history(&run, buf, 4);

    // Second 0: codes 0..19 (mean 9.5); second 1: all 100
    for(int i = 0; i < RUN_SPS; i++) feed(&run, &t, i, out);
    CHECK(run.hist.count == 1);
    CHECK(buf[0] == 9.5f);
    for(int i = 0; i < RUN_SPS - 1; i++) feed(&run, &t, 100, out);
    CHECK(run.hist.count == 1); // not complete yet
    feed(&run, &t, 100, out);
    CHECK(run.hist.count == 2);
    CHECK(buf[1] == 100.0f);

    // Dark 1 (1 s) expired at its 21st sample; confirm marks the second in progress.
    CHECK(run.expired);
    run_confirm(&run, t, ev);
    CHECK(run.hist.mark_count == 1);
    CHECK(run.hist.marks[0] == 2);

    // Buffer of 4: seconds 4 and 5 are lost, not written past the end.
    for(int i = 0; i < 4 * RUN_SPS; i++) feed(&run, &t, 0, out);
    CHECK(run.hist.count == 4);
    CHECK(run.hist.lost == 2);
}

static void test_history_off_by_default(void) {
    Run run;
    RunRec out[2];
    uint32_t t = 0;
    run_init(&run, &cfg_short, true);
    for(int i = 0; i < 3 * RUN_SPS; i++) feed(&run, &t, 0, out);
    CHECK(run.hist.count == 0);
    CHECK(run.hist.lost == 0);
}

static void test_history_window(void) {
    float buf[10] = {0, 1, 2, 3, 4, 5, 6, 7, 8, 9};
    RunHistory h = {.v = buf, .cap = 10, .count = 10};
    float px[8];

    CHECK(run_history_window(&h, 0, 1, px, 8) == 8);
    CHECK(px[0] == 0.0f && px[7] == 7.0f);

    // 4 s per pixel: 0..3, 4..7, then the partial 8..9
    CHECK(run_history_window(&h, 0, 4, px, 8) == 3);
    CHECK(px[0] == 1.5f);
    CHECK(px[1] == 5.5f);
    CHECK(px[2] == 8.5f);

    CHECK(run_history_window(&h, 6, 2, px, 8) == 2);
    CHECK(px[0] == 6.5f && px[1] == 8.5f);

    CHECK(run_history_window(&h, 10, 1, px, 8) == 0);
    CHECK(run_history_window(&h, 0, 1, px, 2) == 2); // limited by max_px
}

// Lines of 4 conversions: sum, count, first n and t, flag precedence T > G
static void test_blocks(void) {
    const RunConfig cfg = {.dark1_s = 1, .led_s = 2, .dark2_s = 1, .per_line = 4};
    Run run;
    RunRec out[2], ev[2];
    run_init(&run, &cfg, false);

    CHECK(run_sample(&run, 1000, 10, true, out) == 0);
    CHECK(run_sample(&run, 1050, 11, true, out) == 0);
    CHECK(run_sample(&run, 1130, 12, true, out) == 0); // gap
    CHECK(run_sample(&run, 1180, -1, true, out) == 1);
    CHECK(out[0].type == RunRecSample && out[0].count == 4);
    CHECK(out[0].n == 0 && out[0].t_ms == 1000);
    CHECK(out[0].code == 32);
    CHECK(out[0].flag == 'G');
    CHECK(out[0].phase == RunPhaseDark1);

    run_sample(&run, 1230, 0, false, out); // timeout, then a gap: T wins
    run_sample(&run, 1310, 0, true, out);
    run_sample(&run, 1360, 0, true, out);
    CHECK(run_sample(&run, 1410, 0, true, out) == 1);
    CHECK(out[0].flag == 'T' && out[0].n == 4 && out[0].t_ms == 1230);
    CHECK(run.timeouts == 1 && run.gaps == 2);

    // Dark 1 (1 s from t = 1000) expires on n = 19 (t = 2010), which also
    // ends line 16-19: the line comes first, then the event
    uint32_t t = 1410;
    size_t k = 0;
    while(!run.expired) {
        t += 50;
        k = run_sample(&run, t, 1, true, out);
    }
    CHECK(run.n == 20 && t == 2010);
    CHECK(k == 2);
    CHECK(out[0].type == RunRecSample && out[0].count == 4 && out[0].n == 16);
    CHECK(out[1].type == RunRecEvent && out[1].event == RunEventExpired && out[1].n == 20);
    run_sample(&run, t += 50, 2, true, out); // n = 20
    run_sample(&run, t += 50, 2, true, out); // n = 21

    // Confirm closes the partial line 20-21, then the event
    CHECK(run_confirm(&run, t + 10, ev) == 2);
    CHECK(ev[0].type == RunRecSample && ev[0].count == 2 && ev[0].n == 20 && ev[0].code == 4);
    CHECK(ev[0].phase == RunPhaseDark1);
    CHECK(ev[1].type == RunRecEvent && ev[1].event == RunEventConfirmed && ev[1].n == 22);

    // The next line is cut to the alignment: 22-23, in the LED phase
    CHECK(run_sample(&run, t += 50, 3, true, out) == 0);
    CHECK(run_sample(&run, t += 50, 3, true, out) == 1);
    CHECK(out[0].count == 2 && out[0].n == 22 && out[0].phase == RunPhaseLed);

    // Abort closes the partial line first
    run_sample(&run, t += 50, 5, true, out);
    CHECK(run_abort(&run, t + 5, ev) == 2);
    CHECK(ev[0].count == 1 && ev[0].n == 24 && ev[0].code == 5);
    CHECK(ev[1].event == RunEventAborted && ev[1].n == 25);
    CHECK(run.phase == RunPhaseDone);
}

// At the dark 2 expiry the partial line comes before the event
static void test_block_dark2_end(void) {
    const RunConfig cfg = {.dark1_s = 1, .led_s = 1, .dark2_s = 1, .per_line = 20};
    Run run;
    RunRec out[2], ev[2];
    run_init(&run, &cfg, false);
    uint32_t t = 0;
    size_t k = 0;
    while(run.phase != RunPhaseDone) {
        t += 50;
        k = run_sample(&run, t, 7, true, out);
        if(run.expired) {
            CHECK(run_confirm(&run, t + 25, ev) >= 1);
        }
    }
    CHECK(k == 2);
    CHECK(out[0].type == RunRecSample && out[0].phase == RunPhaseDark2 && out[0].code == 7 * out[0].count);
    CHECK(out[1].type == RunRecEvent && out[1].event == RunEventExpired && out[1].n == run.n);
    CHECK(out[0].n + out[0].count == run.n);
}

static void test_continuous_record(void) {
    const RunConfig cfg = {.per_line = 5};
    Run run;
    RunRec out[2];
    run_init(&run, &cfg, true);
    CHECK(run.phase == RunPhaseCont);
    CHECK(strcmp(run_phase_name(run.phase), "C") == 0);
    for(int i = 0; i < 7; i++)
        run_sample(&run, 50 * (uint32_t)i, i, true, out);
    CHECK(run_stop(&run, out) == 1);
    CHECK(out[0].count == 2 && out[0].n == 5 && out[0].code == 11);
    CHECK(run_stop(&run, out) == 0);

    char buf[96];
    run_format_rec(buf, sizeof(buf), &out[0]);
    CHECK_STR(buf, "5,250,5.50,2,C,-\n");
    RunRec b = {.type = RunRecSample, .phase = RunPhaseLed, .flag = 'G', .count = 4, .n = 8, .t_ms = 9, .code = -3801};
    run_format_rec(buf, sizeof(buf), &b);
    CHECK_STR(buf, "8,9,-950.25,4,L,G\n");
}

int main(void) {
    test_sample_record_and_flags();
    test_phase_sequence();
    test_confirm_before_expiry_is_ignored();
    test_abort();
    test_continuous_never_expires();
    test_one_second_mean();
    test_run_trace_fits_and_compacts();
    test_trace_marks();
    test_continuous_trace_scrolls();
    test_history();
    test_history_off_by_default();
    test_history_window();
    test_format_records();
    test_format_header_trailer();
    test_blocks();
    test_block_dark2_end();
    test_continuous_record();
    if(failures) {
        printf("%d check(s) failed\n", failures);
        return 1;
    }
    printf("all tests passed\n");
    return 0;
}
