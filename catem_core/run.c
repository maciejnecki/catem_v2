#include "run.h"

#include <stdio.h>
#include <string.h>

void run_init(Run* run, const RunConfig* cfg, bool continuous) {
    memset(run, 0, sizeof(*run));
    run->cfg = *cfg;
    run->continuous = continuous;
    run->phase = continuous ? RunPhaseCont : RunPhaseDark1;
    if(run->cfg.per_line == 0) run->cfg.per_line = 1;
    run->trace.scroll = continuous;
    if(continuous) {
        run->trace.per_point = RUN_SPS; // 1 s means
    } else {
        // The whole set run length fits the graph
        uint32_t total = (cfg->dark1_s + cfg->led_s + cfg->dark2_s) * RUN_SPS;
        run->trace.per_point = (total + RUN_TRACE_LEN - 1) / RUN_TRACE_LEN;
        if(run->trace.per_point == 0) run->trace.per_point = 1;
    }
}

void run_set_history(Run* run, float* buf, size_t cap) {
    run->hist.v = buf;
    run->hist.cap = cap;
}

static void history_add(RunHistory* h, float mean) {
    if(!h->v) return;
    if(h->count < h->cap)
        h->v[h->count++] = mean;
    else
        h->lost++;
}

size_t run_history_window(
    const RunHistory* hist,
    size_t start_s,
    uint32_t spp,
    float* out,
    size_t max_px) {
    size_t px = 0;
    if(spp == 0) return 0;
    for(size_t s = start_s; s < hist->count && px < max_px; s += spp) {
        size_t end = s + spp < hist->count ? s + spp : hist->count;
        float sum = 0;
        for(size_t i = s; i < end; i++)
            sum += hist->v[i];
        out[px++] = sum / (float)(end - s);
    }
    return px;
}

static void trace_add(RunTrace* tr, int32_t code) {
    tr->acc += code;
    if(++tr->acc_n < tr->per_point) return;

    if(tr->count == RUN_TRACE_LEN && !tr->scroll) {
        // Full: average adjacent points in pairs and keep accumulating this
        // point to the doubled length, so every point covers the same time.
        for(size_t i = 0; i < RUN_TRACE_LEN / 2; i++)
            tr->v[i] = (tr->v[2 * i] + tr->v[2 * i + 1]) / 2;
        tr->count = RUN_TRACE_LEN / 2;
        for(size_t i = 0; i < tr->mark_count; i++)
            tr->marks[i] /= 2;
        tr->per_point *= 2;
        return;
    }

    float mean = (float)tr->acc / (float)tr->acc_n;
    tr->acc = 0;
    tr->acc_n = 0;
    if(tr->count == RUN_TRACE_LEN) { // scroll
        memmove(tr->v, tr->v + 1, (RUN_TRACE_LEN - 1) * sizeof(tr->v[0]));
        tr->count--;
    }
    tr->v[tr->count++] = mean;
}

uint32_t run_phase_length_s(const Run* run) {
    switch(run->phase) {
    case RunPhaseDark1:
        return run->cfg.dark1_s;
    case RunPhaseLed:
        return run->cfg.led_s;
    case RunPhaseDark2:
        return run->cfg.dark2_s;
    default:
        return 0;
    }
}

uint32_t run_phase_elapsed_ms(const Run* run) {
    // A phase confirmed after the last sample has not started yet
    if(run->n == 0 || run->last_t_ms < run->phase_start_ms) return 0;
    return run->last_t_ms - run->phase_start_ms;
}

const char* run_phase_name(RunPhase phase) {
    switch(phase) {
    case RunPhaseDark1:
        return "D1";
    case RunPhaseLed:
        return "L";
    case RunPhaseDark2:
        return "D2";
    case RunPhaseCont:
        return "C";
    default:
        return "end";
    }
}

static RunRec event_rec(const Run* run, RunEvent event, uint32_t t_ms) {
    RunRec rec = {
        .type = RunRecEvent,
        .phase = run->phase,
        .event = event,
        .n = run->n,
        .t_ms = t_ms,
    };
    return rec;
}

// Closes the block line being filled, if any; returns the records filled (0 or 1).
static size_t block_close(Run* run, RunRec* out) {
    if(run->blk.count == 0) return 0;
    *out = run->blk;
    run->blk.count = 0;
    return 1;
}

size_t run_sample(Run* run, uint32_t t_ms, int32_t code, bool drdy_ok, RunRec out[2]) {
    // A timeout is usually late as well; it is flagged 'T' only.
    char flag = '-';
    if(!drdy_ok) {
        flag = 'T';
        run->timeouts++;
    } else if(run->n > 0 && t_ms - run->last_t_ms > RUN_GAP_MS) {
        flag = 'G';
        run->gaps++;
    }

    if(run->n == 0) run->phase_start_ms = t_ms; // dark 1 starts at the first sample
    run->last_t_ms = t_ms;

    size_t k = 0;
    RunRec rec = {
        .type = RunRecSample,
        .phase = run->phase,
        .flag = flag,
        .n = run->n,
        .t_ms = t_ms,
        .code = code,
    };
    if(run->cfg.per_line <= 1) {
        out[k++] = rec;
    } else {
        RunRec* blk = &run->blk;
        if(blk->count == 0) {
            *blk = rec;
            blk->code = 0;
        }
        blk->code += code;
        blk->count++;
        if(flag == 'T' || (flag == 'G' && blk->flag == '-')) blk->flag = flag;
        if((run->n + 1) % run->cfg.per_line == 0) k += block_close(run, &out[k]);
    }
    run->n++;

    run->sec_acc += code;
    if(++run->sec_n == RUN_SPS) {
        run->sec_mean = (float)run->sec_acc / RUN_SPS;
        run->have_sec_mean = true;
        history_add(&run->hist, run->sec_mean);
        run->sec_acc = 0;
        run->sec_n = 0;
    }
    trace_add(&run->trace, code);

    if(run->continuous || run->expired) return k;
    if(t_ms - run->phase_start_ms < run_phase_length_s(run) * 1000) return k;

    if(run->phase == RunPhaseDark2) {
        k += block_close(run, &out[k]); // the run ends on this sample
        out[k++] = event_rec(run, RunEventExpired, t_ms);
        run->phase = RunPhaseDone; // the run ends without a confirmation
    } else {
        out[k++] = event_rec(run, RunEventExpired, t_ms);
        run->expired = true;
    }
    return k;
}

size_t run_confirm(Run* run, uint32_t t_ms, RunRec out[2]) {
    if(run->continuous || !run->expired) return 0;
    if(run->phase != RunPhaseDark1 && run->phase != RunPhaseLed) return 0;

    size_t k = block_close(run, &out[0]);
    run->phase = run->phase == RunPhaseDark1 ? RunPhaseLed : RunPhaseDark2;
    run->expired = false;
    run->phase_start_ms = t_ms;
    if(run->trace.mark_count < 2) run->trace.marks[run->trace.mark_count++] = run->trace.count;
    if(run->hist.mark_count < 2) run->hist.marks[run->hist.mark_count++] = run->hist.count;
    out[k++] = event_rec(run, RunEventConfirmed, t_ms);
    return k;
}

size_t run_abort(Run* run, uint32_t t_ms, RunRec out[2]) {
    size_t k = block_close(run, &out[0]);
    out[k++] = event_rec(run, RunEventAborted, t_ms);
    run->phase = RunPhaseDone;
    run->expired = false;
    return k;
}

size_t run_stop(Run* run, RunRec out[1]) {
    return block_close(run, out);
}

int run_format_rec(char* buf, size_t size, const RunRec* rec) {
    if(rec->type == RunRecSample && rec->count) {
        return snprintf(
            buf,
            size,
            "%lu,%lu,%.2f,%u,%s,%c\n",
            (unsigned long)rec->n,
            (unsigned long)rec->t_ms,
            (double)rec->code / rec->count,
            (unsigned)rec->count,
            run_phase_name(rec->phase),
            rec->flag);
    }
    if(rec->type == RunRecSample) {
        return snprintf(
            buf,
            size,
            "%lu,%lu,%ld,%s,%c\n",
            (unsigned long)rec->n,
            (unsigned long)rec->t_ms,
            (long)rec->code,
            run_phase_name(rec->phase),
            rec->flag);
    }

    const char* name = run_phase_name(rec->phase);
    int head = snprintf(
        buf, size, "# event,%lu,%lu,", (unsigned long)rec->n, (unsigned long)rec->t_ms);
    if(head < 0 || (size_t)head >= size) return head;
    switch(rec->event) {
    case RunEventExpired:
        return head + snprintf(buf + head, size - head, "%s expired\n", name);
    case RunEventConfirmed:
        return head + snprintf(buf + head, size - head, "confirmed %s start\n", name);
    case RunEventAborted:
        return head + snprintf(buf + head, size - head, "aborted\n");
    default:
        return head + snprintf(buf + head, size - head, "unknown\n");
    }
}

int run_format_header(char* buf, size_t size, const Run* run, const RunInfo* info) {
    // At 20 lines/s in a bracketed run the header is as in Ch. 4.4.
    const RunConfig* cfg = &run->cfg;
    char phases[64], avg[48] = "";
    if(run->continuous)
        snprintf(phases, sizeof(phases), "continuous");
    else
        snprintf(
            phases,
            sizeof(phases),
            "dark1=%lu,led=%lu,dark2=%lu",
            (unsigned long)cfg->dark1_s,
            (unsigned long)cfg->led_s,
            (unsigned long)cfg->dark2_s);
    bool blocks = cfg->per_line > 1;
    if(blocks)
        snprintf(avg, sizeof(avg), "# avg_samples_per_line,%lu\n", (unsigned long)cfg->per_line);
    return snprintf(
        buf,
        size,
        "# CATEM sensor app %s\n"
        "# start,%04u-%02u-%02u %02u:%02u:%02u\n"
        "# phases_s,%s\n"
        "%s"
        "# vref_V,%.3f\n"
        "# rf_Gohm,%.1f\n"
        "# lsb_uV,%.6f\n"
        "# adc_regs,%02X %02X %02X %02X,%s\n"
        "# temp_start_C,%.2f\n"
        "%s\n",
        info->version,
        info->year,
        info->month,
        info->day,
        info->hour,
        info->minute,
        info->second,
        phases,
        avg,
        (double)RUN_VREF_V,
        (double)(RUN_RF_OHM / 1e9),
        (double)RUN_LSB_UV,
        info->regs[0],
        info->regs[1],
        info->regs[2],
        info->regs[3],
        info->regs_ok ? "PASS" : "FAIL",
        (double)info->temp_start_c,
        blocks ? "n,t_ms,mean_code,count,phase,flag" : "n,t_ms,code,phase,flag");
}

int run_format_trailer(char* buf, size_t size, const Run* run, const RunInfo* info) {
    return snprintf(
        buf,
        size,
        "# end,%s\n"
        "# temp_end_C,%.2f\n"
        "# samples,%lu\n"
        "# gaps,%lu\n"
        "# timeouts,%lu\n"
        "# dropped,%lu\n",
        info->aborted ? "aborted" : "complete",
        (double)info->temp_end_c,
        (unsigned long)run->n,
        (unsigned long)run->gaps,
        (unsigned long)run->timeouts,
        (unsigned long)info->dropped);
}
