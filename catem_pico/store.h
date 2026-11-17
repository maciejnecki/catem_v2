// CATEM Pico recorder: RAM copy of a run and the file rendered from it.
// Plain C, no platform calls. See SENSOR_APP.md Ch. 7.
//
// Every file record (sample line, block line or event) is packed into 12
// bytes. The sample number n of a sample line is not stored: it is rebuilt
// while rendering by counting conversions (1 per raw line, count per block
// line). Events keep their n, since one can fall inside a block line.

#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#include "run.h"

typedef struct {
    uint32_t t_ms;
    int32_t code; // code, the sum of the codes for a block line, or n for an event
    uint32_t w; // bit 0 type, 1-3 phase, 4-5 flag, 6-7 event, 8-12 count
} StoreRec;

typedef struct {
    StoreRec* v;
    size_t cap;
    size_t count;
    uint32_t lost; // records not kept because the copy was full
} Store;

void store_init(Store* st, StoreRec* buf, size_t cap);
void store_add(Store* st, const RunRec* rec);

// Unpacks record i; for a sample line n is supplied by the caller (the
// conversions so far).
RunRec store_get(const Store* st, size_t i, uint32_t n);

// Calls line() for every line of the file: header, records, trailer.
void store_render(
    const Store* st,
    const Run* run,
    const RunInfo* info,
    void (*line)(const char* s, size_t len, void* ctx),
    void* ctx);

// CRC-32 (IEEE 802.3, as zlib). Start with crc = 0.
uint32_t crc32_update(uint32_t crc, const void* data, size_t len);
