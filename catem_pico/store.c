#include "store.h"

static const char flags[] = {'-', 'T', 'G'};

void store_init(Store* st, StoreRec* buf, size_t cap) {
    st->v = buf;
    st->cap = cap;
    st->count = 0;
    st->lost = 0;
}

void store_add(Store* st, const RunRec* rec) {
    if(st->count == st->cap) {
        st->lost++;
        return;
    }
    uint32_t f = 0;
    while(f < 3 && flags[f] != rec->flag)
        f++;
    if(f == 3) f = 0; // events carry no flag
    StoreRec* s = &st->v[st->count++];
    s->t_ms = rec->t_ms;
    // An event can fall inside a block line, so its n is kept; it has no code.
    s->code = rec->type == RunRecEvent ? (int32_t)rec->n : rec->code;
    s->w = (uint32_t)(rec->type & 1) | ((uint32_t)(rec->phase & 7) << 1) | (f << 4) |
           ((uint32_t)(rec->event & 3) << 6) | ((uint32_t)(rec->count & 31) << 8);
}

RunRec store_get(const Store* st, size_t i, uint32_t n) {
    const StoreRec* s = &st->v[i];
    RunRec rec = {
        .type = s->w & 1,
        .phase = (s->w >> 1) & 7,
        .event = (s->w >> 6) & 3,
        .flag = 0,
        .count = (s->w >> 8) & 31,
        .n = n,
        .t_ms = s->t_ms,
        .code = s->code,
    };
    if(rec.type == RunRecSample) {
        rec.flag = flags[(s->w >> 4) & 3];
    } else {
        rec.n = (uint32_t)s->code;
        rec.code = 0;
    }
    return rec;
}

void store_render(
    const Store* st,
    const Run* run,
    const RunInfo* info,
    void (*line)(const char* s, size_t len, void* ctx),
    void* ctx) {
    char buf[512];
    int len = run_format_header(buf, sizeof(buf), run, info);
    line(buf, (size_t)len, ctx);

    uint32_t n = 0;
    for(size_t i = 0; i < st->count; i++) {
        RunRec rec = store_get(st, i, n);
        if(rec.type == RunRecSample) n += rec.count ? rec.count : 1;
        len = run_format_rec(buf, sizeof(buf), &rec);
        line(buf, (size_t)len, ctx);
    }

    len = run_format_trailer(buf, sizeof(buf), run, info);
    line(buf, (size_t)len, ctx);
}

uint32_t crc32_update(uint32_t crc, const void* data, size_t len) {
    const uint8_t* p = data;
    crc = ~crc;
    while(len--) {
        crc ^= *p++;
        for(int k = 0; k < 8; k++)
            crc = (crc >> 1) ^ (0xEDB88320u & (0u - (crc & 1)));
    }
    return ~crc;
}
