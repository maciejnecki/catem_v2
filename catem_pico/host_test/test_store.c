// Host unit tests for store.c. Build and run with run_tests.sh.

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "../store.h"

static int failures;

#define CHECK(cond)                                                \
    do {                                                           \
        if(!(cond)) {                                              \
            printf("FAIL %s:%d: %s\n", __FILE__, __LINE__, #cond); \
            failures++;                                            \
        }                                                          \
    } while(0)

typedef struct {
    char* s;
    size_t len;
} Text;

static void text_add(Text* t, const char* s, size_t len) {
    t->s = realloc(t->s, t->len + len + 1);
    memcpy(t->s + t->len, s, len);
    t->len += len;
    t->s[t->len] = 0;
}

static void text_line(const char* s, size_t len, void* ctx) {
    text_add(ctx, s, len);
}

static void test_crc32(void) {
    CHECK(crc32_update(0, "123456789", 9) == 0xCBF43926u);
    // In pieces gives the same result
    uint32_t c = crc32_update(0, "1234", 4);
    CHECK(crc32_update(c, "56789", 5) == 0xCBF43926u);
}

static void test_pack_round_trip(void) {
    StoreRec buf[4];
    Store st;
    store_init(&st, buf, 4);
    RunRec a = {.type = RunRecSample, .phase = RunPhaseDark2, .flag = 'G', .n = 7, .t_ms = 4000000000u, .code = -8388608};
    RunRec b = {.type = RunRecSample, .phase = RunPhaseLed, .flag = 'T', .n = 8, .t_ms = 1, .code = 8388607};
    RunRec e = {.type = RunRecEvent, .phase = RunPhaseLed, .event = RunEventConfirmed, .n = 9, .t_ms = 123};
    RunRec c = {.type = RunRecSample, .phase = RunPhaseCont, .flag = 'T', .count = 20, .n = 40, .t_ms = 77, .code = -167772160};
    store_add(&st, &a);
    store_add(&st, &b);
    store_add(&st, &e);

    RunRec g = store_get(&st, 0, 7);
    CHECK(memcmp(&g, &a, sizeof(g)) == 0);
    g = store_get(&st, 1, 8);
    CHECK(memcmp(&g, &b, sizeof(g)) == 0);
    g = store_get(&st, 2, 9);
    CHECK(memcmp(&g, &e, sizeof(g)) == 0);
    store_add(&st, &c);
    g = store_get(&st, 3, 40);
    CHECK(memcmp(&g, &c, sizeof(g)) == 0);
}

static void test_full_counts_lost(void) {
    StoreRec buf[2];
    Store st;
    store_init(&st, buf, 2);
    RunRec r = {.type = RunRecSample, .flag = '-'};
    for(int i = 0; i < 5; i++)
        store_add(&st, &r);
    CHECK(st.count == 2);
    CHECK(st.lost == 3);
}

// A whole run through run.c: the file rendered from the store must equal
// the lines as formatted live, byte for byte. Continuous runs stop after 30 s.
static void check_render_equals_live(uint32_t per_line, bool continuous) {
    static StoreRec buf[2000];
    Store st;
    store_init(&st, buf, 2000);
    RunConfig cfg = {.dark1_s = 10, .led_s = 20, .dark2_s = 10, .per_line = per_line};
    RunInfo info = {.version = "pico 1.0", .year = 2026, .month = 10, .day = 26, .hour = 9,
                    .minute = 5, .second = 3, .regs = {1, 4, 0x50, 2}, .regs_ok = true,
                    .temp_start_c = 24.19f};
    Run run;
    run_init(&run, &cfg, continuous);

    Text live = {0};
    char line[512];
    int len = run_format_header(line, sizeof(line), &run, &info);
    text_add(&live, line, (size_t)len);

    uint32_t t = 5000;
    int32_t code = -9500;
    RunRec out[2], ev[2];
    for(;;) {
        size_t k = 0, ke = 0;
        if(continuous && t > 35000) {
            ke = run_stop(&run, ev);
        } else {
            t += (run.n % 97 == 50) ? 80 : 50; // some gaps
            code += (int32_t)(run.n % 13) - 6;
            k = run_sample(&run, t, code, run.n % 211 != 100, out);
            // Confirm 3 s after each expiry
            if(run.expired && t - run.phase_start_ms > run_phase_length_s(&run) * 1000 + 3000)
                ke = run_confirm(&run, t + 10, ev);
        }
        for(size_t i = 0; i < k + ke; i++) {
            const RunRec* r = i < k ? &out[i] : &ev[i - k];
            store_add(&st, r);
            len = run_format_rec(line, sizeof(line), r);
            text_add(&live, line, (size_t)len);
        }
        if(run.phase == RunPhaseDone || (continuous && t > 35000)) break;
    }
    info.temp_end_c = 24.31f;
    info.dropped = 2;
    len = run_format_trailer(line, sizeof(line), &run, &info);
    text_add(&live, line, (size_t)len);

    Text rendered = {0};
    store_render(&st, &run, &info, text_line, &rendered);
    CHECK(st.lost == 0);
    CHECK(run.gaps > 0 && run.timeouts > 0);
    if(!continuous) CHECK(strstr(live.s, "confirmed D2 start") != NULL);
    if(per_line > 1) CHECK(strstr(live.s, "mean_code,count") != NULL);
    CHECK(rendered.len == live.len);
    CHECK(strcmp(rendered.s, live.s) == 0);
    CHECK(crc32_update(0, rendered.s, rendered.len) == crc32_update(0, live.s, live.len));
    free(live.s);
    free(rendered.s);
}

static void test_render_equals_live(void) {
    check_render_equals_live(1, false);
    check_render_equals_live(4, false);
    check_render_equals_live(20, false);
    check_render_equals_live(1, true);
    check_render_equals_live(5, true);
}

int main(void) {
    test_crc32();
    test_pack_round_trip();
    test_full_counts_lost();
    test_render_equals_live();
    if(failures) {
        printf("%d check(s) failed\n", failures);
        return 1;
    }
    printf("all store tests passed\n");
    return 0;
}
