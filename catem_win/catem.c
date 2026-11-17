// CATEM Windows console app: the Windows port of apps/catem_mac/catem.c
// (SENSOR_APP.md Ch. 27). Shows and stores the runs recorded by the Pico 2
// (apps/catem_pico). The run itself executes on the Pico; this app sends
// commands, writes the file lines unchanged, checks the file against the
// Pico's RAM copy and plots. See SENSOR_APP.md Ch. 7.
//
// Only the operating-system parts differ from the Mac app: COM port instead
// of /dev/cu.usbmodem*, the Windows console instead of termios, and the
// Windows calls for file sync, no-overwrite save, sound and keep-awake.

#define WIN32_LEAN_AND_MEAN
#define NOMINMAX

#include <windows.h>
#include <setupapi.h>
#include <shlobj.h>

#include <direct.h>
#include <errno.h>
#include <fcntl.h>
#include <io.h>
#include <math.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <time.h>

#include "run.h"
#include "store.h"

#define DARK_STEP 10
#define DARK_MIN  10
#define DARK_MAX  1800
#define LED_STEP  30
#define LED_MIN   30
#define LED_MAX   3600
#define PICO_COPY_LINES 36000 // RAM copy records (catem_pico/main.c)
#define TIMED_STEP 5
#define TIMED_MIN  5
#define TIMED_MAX  300
#define TIMED_DEFAULT 20
#define BLIP_HALF  10 // local median over n - 10 .. n + 10 (about 1 s)
// Blip threshold setting: a blip is more than blip_k x the robust noise sigma from the local median
#define BLIP_K_MIN     1
#define BLIP_K_MAX     20
#define BLIP_K_DEFAULT 10

// CSV rates in lines per second; each line is the mean of 20 / rate conversions (Ch. 10)
static const unsigned csv_rates[] = {20, 10, 5, 4, 2, 1};
#define N_RATES (sizeof(csv_rates) / sizeof(csv_rates[0]))

typedef enum { ScrMenu, ScrSettings, ScrWiring, ScrRun, ScrCont, ScrTimed, ScrVerify, ScrEnd, ScrReview, ScrError } Screen;

typedef struct { // one @s line
    char mode;
    char phase[4];
    int expired;
    unsigned long elapsed_ms, len_s, n;
    unsigned long gaps, timeouts, dropped, stored, lost;
} Status;

typedef struct { // one timed average, in ADC codes
    char time[20]; // YYYY-MM-DD HH:MM:SS at the start
    unsigned len_s;
    float mean, sd, sigma; // sigma: robust noise from the local-median residuals
    unsigned used, rejected, missing;
} Timed;

typedef struct { // 1 s means, NaN where missing
    float* v;
    size_t n, cap;
    size_t marks[2];
    size_t nmarks;
} Series;

static struct {
    char dir[512];
    // serial
    HANDLE com; // the Pico's COM port, INVALID_HANDLE_VALUE when not connected
    char port[128];
    char in[16384];
    size_t in_len;
    double next_try;
    // settings
    RunConfig cfg;
    int set_row;
    Screen scr;
    // run, as recorded on the Pico
    RunConfig run_cfg;
    bool crec; // the recording is continuous (no phases)
    char start[20]; // YYYY-MM-DD HH:MM:SS
    FILE* file;
    double last_sync;
    Status st;
    bool have_st, abort_prompt;
    Series live;
    // 1 s means, built here from the @v conversions (complete seconds only)
    unsigned long acc_sec;
    double acc;
    unsigned acc_n;
    float sec_mean; // latest complete second, NaN before the first
    // continuous raw: every conversion, indexed by n
    bool raw;
    Series conv;
    float last_code;
    unsigned long last_n;
    // timed average
    unsigned timed_s; // setting
    unsigned blip_k; // setting: reject threshold in noise sd
    bool timed_on;
    unsigned long timed_start_n, timed_end_n; // conversions start_n .. end_n - 1
    char timed_time[20];
    Timed* results; // every result of the session
    size_t nresults, results_cap;
    FILE* timed_file; // the session's results table, from the first result
    char timed_name[64];
    char timed_err[160];
    float temp;
    // end of run
    FILE* dump;
    bool recovered, verified, discard_prompt, pending_clear, pico_holds;
    char note[256];
    // review
    Series rev;
    char* rphase; // phase letter per second
    uint32_t spp;
    size_t cur;
    // wiring check
    char check[160];
    char hints[5][160];
    int nhints;
    char err[256];
    bool fw_mismatch; // the Pico's @state does not have this app's fields
} g = {.com = INVALID_HANDLE_VALUE};

// True while the Pico's COM port is open.
static bool connected(void) {
    return g.com != INVALID_HANDLE_VALUE;
}

// ---------------------------------------------------------------- helpers

// Seconds from an arbitrary start; used for intervals only.
static double now_s(void) {
    static LARGE_INTEGER freq;
    LARGE_INTEGER count;
    if(!freq.QuadPart) QueryPerformanceFrequency(&freq);
    QueryPerformanceCounter(&count);
    return (double)count.QuadPart / (double)freq.QuadPart;
}

// Text of the last Windows error, for messages.
static const char* win_error(void) {
    static char msg[160];
    DWORD code = GetLastError();
    if(!FormatMessageA(FORMAT_MESSAGE_FROM_SYSTEM | FORMAT_MESSAGE_IGNORE_INSERTS, NULL, code, 0, msg, sizeof(msg),
                       NULL))
        snprintf(msg, sizeof(msg), "Windows error %lu", (unsigned long)code);
    msg[strcspn(msg, "\r\n")] = 0;
    return msg;
}

// Writes a file's data through to the disk (fsync on the Mac); 0 on success.
static int file_sync(FILE* f) {
    return _commit(_fileno(f));
}

static void path(char* out, size_t size, const char* name) {
    snprintf(out, size, "%s/%s", g.dir, name);
}

static void beep(void) {
    fputs("\a", stdout);
    MessageBeep(MB_ICONASTERISK);
}

static void series_clear(Series* s) {
    free(s->v);
    memset(s, 0, sizeof(*s));
}

static void series_set(Series* s, size_t i, float v) {
    if(i >= s->cap) {
        size_t cap = s->cap ? s->cap : 1024;
        while(cap <= i)
            cap *= 2;
        s->v = realloc(s->v, cap * sizeof(float));
        s->cap = cap;
    }
    while(s->n <= i)
        s->v[s->n++] = NAN;
    s->v[i] = v;
}

static void series_mark(Series* s, size_t sec) {
    if(s->nmarks < 2) s->marks[s->nmarks++] = sec;
}

static RunHistory as_history(const Series* s) {
    RunHistory h = {.v = s->v, .cap = s->cap, .count = s->n};
    return h;
}

// Size and CRC-32 of a file; false if it cannot be read.
static bool file_crc(const char* p, unsigned long* bytes, uint32_t* crc) {
    FILE* f = fopen(p, "rb");
    if(!f) return false;
    char buf[65536];
    size_t k;
    *bytes = 0;
    *crc = 0;
    while((k = fread(buf, 1, sizeof(buf), f)) > 0) {
        *crc = crc32_update(*crc, buf, k);
        *bytes += k;
    }
    fclose(f);
    return true;
}

// ---------------------------------------------------------------- settings

static unsigned csv_rate(const RunConfig* c) {
    return RUN_SPS / (c->per_line ? c->per_line : 1);
}

// "30 min", "2.5 h": how long the Pico RAM copy lasts at this many lines/s
static void copy_time(char* buf, size_t size, unsigned rate) {
    unsigned min = PICO_COPY_LINES / rate / 60;
    if(min < 60)
        snprintf(buf, size, "%u min", min);
    else if(min % 60)
        snprintf(buf, size, "%u.%u h", min / 60, min % 60 * 10 / 60);
    else
        snprintf(buf, size, "%u h", min / 60);
}

static void settings_load(void) {
    g.cfg = (RunConfig){.dark1_s = 60, .led_s = 600, .dark2_s = 60, .per_line = 1};
    g.timed_s = TIMED_DEFAULT;
    g.blip_k = BLIP_K_DEFAULT;
    char p[600];
    path(p, sizeof(p), "settings.txt");
    FILE* f = fopen(p, "r");
    if(!f) return;
    RunConfig c = {0};
    unsigned rate = RUN_SPS, timed = TIMED_DEFAULT, blip_k = BLIP_K_DEFAULT;
    char line[64];
    while(fgets(line, sizeof(line), f)) {
        sscanf(line, "dark1_s=%u", &c.dark1_s);
        sscanf(line, "led_s=%u", &c.led_s);
        sscanf(line, "dark2_s=%u", &c.dark2_s);
        sscanf(line, "csv_per_s=%u", &rate);
        sscanf(line, "timed_s=%u", &timed);
        sscanf(line, "blip_k=%u", &blip_k);
    }
    fclose(f);
    if(c.dark1_s >= DARK_MIN && c.dark1_s <= DARK_MAX && c.led_s >= LED_MIN && c.led_s <= LED_MAX &&
       c.dark2_s >= DARK_MIN && c.dark2_s <= DARK_MAX)
        g.cfg = c;
    g.cfg.per_line = 1;
    for(size_t i = 0; i < N_RATES; i++)
        if(csv_rates[i] == rate) g.cfg.per_line = RUN_SPS / rate;
    if(timed >= TIMED_MIN && timed <= TIMED_MAX && timed % TIMED_STEP == 0) g.timed_s = timed;
    if(blip_k >= BLIP_K_MIN && blip_k <= BLIP_K_MAX) g.blip_k = blip_k;
}

static void settings_save(void) {
    char p[600];
    path(p, sizeof(p), "settings.txt");
    FILE* f = fopen(p, "w");
    if(!f) return;
    fprintf(f, "dark1_s=%u\nled_s=%u\ndark2_s=%u\ncsv_per_s=%u\ntimed_s=%u\nblip_k=%u\n", g.cfg.dark1_s,
            g.cfg.led_s, g.cfg.dark2_s, csv_rate(&g.cfg), g.timed_s, g.blip_k);
    fclose(f);
}

// ---------------------------------------------------------------- serial

// Writes all of buf to the port; false on failure.
static bool com_write(HANDLE com, const char* buf, size_t len) {
    DWORD put = 0;
    return WriteFile(com, buf, (DWORD)len, &put, NULL) && put == len;
}

// Reads whatever has arrived, without waiting; -1 if the port failed (unplugged).
static long com_read(HANDLE com, char* buf, size_t size) {
    DWORD got = 0;
    if(!ReadFile(com, buf, (DWORD)size, &got, NULL)) return -1;
    return (long)got;
}

static void pico_send(const char* fmt, ...) {
    if(!connected()) return;
    char buf[128];
    va_list ap;
    va_start(ap, fmt);
    int len = vsnprintf(buf, sizeof(buf) - 1, fmt, ap);
    va_end(ap);
    buf[len++] = '\n';
    if(!com_write(g.com, buf, (size_t)len)) {
        // a failed write shows up as a read error next
    }
}

static void pico_close(void) {
    if(connected()) CloseHandle(g.com);
    g.com = INVALID_HANDLE_VALUE;
    g.in_len = 0;
}

// COM ports of the USB devices now present with the Raspberry Pi vendor ID
// (2E8A), as "COM5". Other serial devices (a Flipper, Bluetooth ports) are
// never opened.
static size_t pico_ports(char ports[][16], size_t max) {
    static const GUID ports_class = {0x4D36E978, 0xE325, 0x11CE, {0xBF, 0xC1, 0x08, 0x00, 0x2B, 0xE1, 0x03, 0x18}};
    HDEVINFO set = SetupDiGetClassDevsA(&ports_class, NULL, NULL, DIGCF_PRESENT);
    if(set == INVALID_HANDLE_VALUE) return 0;
    size_t count = 0;
    SP_DEVINFO_DATA dev = {.cbSize = sizeof(dev)};
    for(DWORD index = 0; count < max && SetupDiEnumDeviceInfo(set, index, &dev); index++) {
        char hwid[512] = {0};
        if(!SetupDiGetDeviceRegistryPropertyA(set, &dev, SPDRP_HARDWAREID, NULL, (BYTE*)hwid, sizeof(hwid) - 2, NULL) ||
           !strstr(hwid, "VID_2E8A"))
            continue;
        HKEY key = SetupDiOpenDevRegKey(set, &dev, DICS_FLAG_GLOBAL, 0, DIREG_DEV, KEY_READ);
        if(key == INVALID_HANDLE_VALUE) continue;
        char name[16] = {0};
        DWORD size = sizeof(name) - 1, type = 0;
        if(RegQueryValueExA(key, "PortName", NULL, &type, (BYTE*)name, &size) == ERROR_SUCCESS && type == REG_SZ &&
           strncmp(name, "COM", 3) == 0)
            snprintf(ports[count++], 16, "%s", name);
        RegCloseKey(key);
    }
    SetupDiDestroyDeviceInfoList(set);
    return count;
}

// Opens a COM port raw, with DTR on (the Pico only sends while DTR is set)
// and reads that return at once; INVALID_HANDLE_VALUE on failure.
static HANDLE com_open(const char* name) {
    char dev[32];
    snprintf(dev, sizeof(dev), "\\\\.\\%s", name);
    HANDLE com = CreateFileA(dev, GENERIC_READ | GENERIC_WRITE, 0, NULL, OPEN_EXISTING, 0, NULL);
    if(com == INVALID_HANDLE_VALUE) return com;
    DCB dcb = {.DCBlength = sizeof(dcb)};
    GetCommState(com, &dcb);
    dcb.BaudRate = CBR_115200;
    dcb.ByteSize = 8;
    dcb.Parity = NOPARITY;
    dcb.StopBits = ONESTOPBIT;
    dcb.fBinary = TRUE;
    dcb.fParity = FALSE;
    dcb.fOutxCtsFlow = FALSE;
    dcb.fOutxDsrFlow = FALSE;
    dcb.fDsrSensitivity = FALSE;
    dcb.fOutX = FALSE;
    dcb.fInX = FALSE;
    dcb.fDtrControl = DTR_CONTROL_ENABLE;
    dcb.fRtsControl = RTS_CONTROL_ENABLE;
    COMMTIMEOUTS timeouts = {.ReadIntervalTimeout = MAXDWORD, .WriteTotalTimeoutConstant = 500};
    if(!SetCommState(com, &dcb) || !SetCommTimeouts(com, &timeouts)) {
        CloseHandle(com);
        return INVALID_HANDLE_VALUE;
    }
    PurgeComm(com, PURGE_RXCLEAR | PURGE_TXCLEAR);
    return com;
}

// Tries each Pico COM port with "state"; keeps the first that answers.
// The @state reply is left in the input buffer.
static bool pico_open(void) {
    char ports[16][16];
    size_t nports = pico_ports(ports, 16);
    for(size_t i = 0; i < nports && !connected(); i++) {
        HANDLE com = com_open(ports[i]);
        if(com == INVALID_HANDLE_VALUE) continue;
        if(!com_write(com, "\nstate\n", 7)) {
            CloseHandle(com);
            continue;
        }
        char buf[4096];
        size_t len = 0;
        double t0 = now_s();
        char* hit = NULL;
        while(!hit && now_s() - t0 < 0.8 && len < sizeof(buf) - 1) {
            Sleep(20);
            long k = com_read(com, buf + len, sizeof(buf) - 1 - len);
            if(k > 0) len += (size_t)k;
            buf[len] = 0;
            hit = strstr(buf, "@state,");
        }
        if(hit) {
            g.com = com;
            snprintf(g.port, sizeof(g.port), "%s", ports[i]);
            g.in_len = len - (size_t)(hit - buf); // drop anything before the reply
            memcpy(g.in, hit, g.in_len);
        } else {
            CloseHandle(com);
        }
    }
    return connected();
}

// ---------------------------------------------------------------- run flow

static void set_error(const char* fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(g.err, sizeof(g.err), fmt, ap);
    va_end(ap);
    g.scr = ScrError;
}

static void open_unsaved(const char* mode) {
    char p[600];
    path(p, sizeof(p), "unsaved.csv");
    g.file = fopen(p, mode);
    g.last_sync = now_s();
}

static void close_unsaved(void) {
    if(!g.file) return;
    fflush(g.file);
    file_sync(g.file);
    fclose(g.file);
    g.file = NULL;
}

// Clears the live graphs, the 1 s mean and the status before new data.
static void live_reset(void) {
    series_clear(&g.live);
    series_clear(&g.conv);
    g.acc_sec = (unsigned long)-1;
    g.sec_mean = NAN;
    g.last_code = NAN;
    g.have_st = false;
}

static void run_begin_display(void) {
    live_reset();
    g.raw = false;
    g.abort_prompt = false;
    g.scr = ScrRun;
}

// Opens a new unsaved.csv and sets the start time; false (error screen) on failure.
static bool new_recording(bool crec) {
    _mkdir(g.dir);
    open_unsaved("wb");
    if(!g.file) {
        set_error("Cannot create %s/unsaved.csv: %s", g.dir, strerror(errno));
        return false;
    }
    time_t t = time(NULL);
    strftime(g.start, sizeof(g.start), "%Y-%m-%d %H:%M:%S", localtime(&t));
    g.run_cfg = g.cfg;
    g.crec = crec;
    g.recovered = false;
    return true;
}

static void start_run(void) {
    if(!new_recording(false)) return;
    run_begin_display();
    pico_send("start %u %u %u %u %s", g.cfg.dark1_s, g.cfg.led_s, g.cfg.dark2_s, g.cfg.per_line, g.start);
}

// From continuous mode: restarts it on the Pico as a recording.
static void start_crec(void) {
    if(!new_recording(true)) return;
    live_reset();
    pico_send("stop");
    pico_send("crec %u %s", g.cfg.per_line, g.start);
}

static void go_end(bool verified, const char* fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(g.note, sizeof(g.note), fmt, ap);
    va_end(ap);
    g.verified = verified;
    g.discard_prompt = false;
    g.scr = ScrEnd;
}

// @sum: compare the Mac file with the Pico's RAM copy; fetch the copy if they differ.
static void on_sum(const char* line) {
    char done[16];
    unsigned long lines, bytes, live_bytes;
    unsigned int crc, live_crc;
    if(sscanf(line, "@sum,%15[^,],%lu,%lu,%x,%lu,%x", done, &lines, &bytes, &crc, &live_bytes, &live_crc) != 6)
        return;
    close_unsaved();
    g.pico_holds = true;
    if(strcmp(done, "complete") != 0) {
        go_end(false, "NOT VERIFIED: the Pico RAM copy is incomplete (run over 40 min); file = live stream");
        return;
    }
    char p[600];
    path(p, sizeof(p), "unsaved.csv");
    unsigned long have = 0;
    uint32_t have_crc = 0;
    bool exists = file_crc(p, &have, &have_crc);
    if(exists && have == bytes && have_crc == crc) {
        go_end(true, "VERIFIED against the Pico copy: %lu lines, %lu bytes, CRC %08x", lines, bytes, crc);
        return;
    }
    path(p, sizeof(p), "unsaved.tmp");
    g.dump = fopen(p, "wb");
    if(!g.dump) {
        go_end(false, "NOT VERIFIED: cannot create unsaved.tmp: %s", strerror(errno));
        return;
    }
    snprintf(g.note, sizeof(g.note), "Mac file %lu bytes, Pico copy %lu bytes: fetching the Pico copy", have, bytes);
    g.scr = ScrVerify;
    pico_send("dump");
}

static void on_dump_end(const char* line) {
    unsigned long bytes;
    unsigned int crc;
    bool ok = sscanf(line, "@dump,end,%lu,%x", &bytes, &crc) == 2;
    fflush(g.dump);
    file_sync(g.dump);
    fclose(g.dump);
    g.dump = NULL;
    char tmp[600], dst[600];
    path(tmp, sizeof(tmp), "unsaved.tmp");
    path(dst, sizeof(dst), "unsaved.csv");
    unsigned long have = 0;
    uint32_t have_crc = 0;
    if(ok && file_crc(tmp, &have, &have_crc) && have == bytes && have_crc == crc &&
       MoveFileExA(tmp, dst, MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH)) {
        go_end(true, "VERIFIED: file replaced by the Pico copy (%lu bytes, CRC %08x)", bytes, crc);
    } else {
        remove(tmp);
        go_end(false, "NOT VERIFIED: the Pico copy did not arrive intact; file = live stream");
    }
}

// True on the screens that belong to a recording on the Pico.
static bool recording_screen(void) {
    return g.scr == ScrRun || g.scr == ScrVerify || (g.scr == ScrCont && g.crec);
}

// @state: decides what to do on every (re)connection.
static void on_state(const char* line) {
    char st[8];
    unsigned d1, led, d2, k;
    unsigned long n, stored, lost;
    int cont;
    char start[20];
    g.fw_mismatch = sscanf(line, "@state,%7[^,],%u,%u,%u,%19[^,],%lu,%lu,%lu,%d,%u", st, &d1, &led, &d2, start,
                           &n, &stored, &lost, &cont, &k) != 10;
    if(g.fw_mismatch) return;
    bool run = strcmp(st, "run") == 0, done = strcmp(st, "done") == 0;

    if((run || done) && g.pending_clear) {
        pico_send("clear"); // the user already saved or discarded this run
        g.pending_clear = false;
        return;
    }
    g.pending_clear = false;
    if(run || done) {
        if(!recording_screen()) {
            // Take up the Pico's run (app restarted while it was recording)
            g.run_cfg = (RunConfig){.dark1_s = d1, .led_s = led, .dark2_s = d2, .per_line = k};
            snprintf(g.start, sizeof(g.start), "%s", start);
            g.recovered = false;
            g.crec = cont;
            run_begin_display();
            if(cont) g.scr = done ? ScrVerify : ScrCont;
        }
        if(g.dump) { // a dump was cut off; start the check again
            fclose(g.dump);
            g.dump = NULL;
        }
        if(run && !g.file) open_unsaved("ab");
        if(done) pico_send("sum");
    } else if(strcmp(st, "cont") == 0) {
        if((g.scr != ScrCont && g.scr != ScrTimed) || g.crec) pico_send("stop");
    } else if(recording_screen()) { // idle
        close_unsaved();
        g.pico_holds = false;
        go_end(false, "NOT VERIFIED: the Pico restarted during the run and its copy is lost; file = live stream");
    }
}

static void on_status(const char* line) {
    Status s;
    // Older firmware: @s has 12 fields (it still carries the mean) and there are no @v lines
    size_t commas = 0;
    for(const char* c = line; *c; c++)
        commas += *c == ',';
    if(commas != 11) {
        g.fw_mismatch = true;
        return;
    }
    if(sscanf(line, "@s,%c,%3[^,],%d,%lu,%lu,%lu,%lu,%lu,%lu,%lu,%lu", &s.mode, s.phase, &s.expired,
              &s.elapsed_ms, &s.len_s, &s.n, &s.gaps, &s.timeouts, &s.dropped, &s.stored, &s.lost) != 11)
        return;
    if(g.crec && s.mode == 'c') return; // from the continuous session before the recording
    bool newly_expired = s.expired && !(g.have_st && g.st.expired && strcmp(g.st.phase, s.phase) == 0);
    if(s.mode == 'r' && g.scr == ScrRun && newly_expired) beep();
    g.st = s;
    g.have_st = true;
}

static int compare_float(const void* a, const void* b) {
    float x = *(const float*)a, y = *(const float*)b;
    return (x > y) - (x < y);
}

// Median of values[0 .. count), count > 0; sorts values.
static float median(float* values, size_t count) {
    qsort(values, count, sizeof(float), compare_float);
    return count % 2 ? values[count / 2] : (values[count / 2 - 1] + values[count / 2]) / 2;
}

// One CSV field: value to the given decimals, empty if NaN.
static void csv_value(FILE* f, double value, int decimals) {
    if(!isnan(value)) fprintf(f, "%.*f", decimals, value);
    fputc(',', f);
}

// Creates timed_YYYYMMDD_HHMMSS.csv (never over an existing file) and writes the header.
static bool timed_open(const char* start) {
    unsigned y, mo, d, h, mi, sec;
    sscanf(start, "%u-%u-%u %u:%u:%u", &y, &mo, &d, &h, &mi, &sec);
    char p[600];
    for(int k = 1; k < 10 && !g.timed_file; k++) {
        if(k == 1)
            snprintf(g.timed_name, sizeof(g.timed_name), "timed_%04u%02u%02u_%02u%02u%02u.csv", y, mo, d, h, mi, sec);
        else
            snprintf(g.timed_name, sizeof(g.timed_name), "timed_%04u%02u%02u_%02u%02u%02u_%d.csv", y, mo, d, h, mi,
                     sec, k);
        path(p, sizeof(p), g.timed_name);
        int fd = _open(p, _O_WRONLY | _O_CREAT | _O_EXCL | _O_BINARY, _S_IREAD | _S_IWRITE);
        if(fd >= 0) g.timed_file = _fdopen(fd, "wb");
        if(!g.timed_file && errno != EEXIST) break;
    }
    if(!g.timed_file) {
        snprintf(g.timed_err, sizeof(g.timed_err), "CANNOT CREATE %s: %s", g.timed_name, strerror(errno));
        return false;
    }
    fprintf(g.timed_file,
            "# CATEM timed average\n"
            "# start,%s\n"
            "# temp_start_C,%.2f\n"
            "# method,local median of +-%d conversions; reject |residual| > %u x noise sd; "
            "noise sd = 1.4826 x median |residual|\n"
            "# fa_per_code,%.9g\n"
            "start,len_s,mean_fA,sd_fA,noise_sd_fA,mean_code,sd_code,noise_sd_code,used,rejected,missing\n",
            start, (double)g.temp, BLIP_HALF, g.blip_k, RUN_FA_PER_CODE);
    return true;
}

// Appends one result to the session's file, opening it on the first; synced at once.
static void timed_save(const Timed* r) {
    if(!g.timed_file && (g.timed_err[0] || !timed_open(r->time))) return;
    FILE* f = g.timed_file;
    fprintf(f, "%s,%u,", r->time, r->len_s);
    csv_value(f, (double)r->mean * RUN_FA_PER_CODE, 4);
    csv_value(f, (double)r->sd * RUN_FA_PER_CODE, 4);
    csv_value(f, (double)r->sigma * RUN_FA_PER_CODE, 4);
    csv_value(f, (double)r->mean, 2);
    csv_value(f, (double)r->sd, 2);
    csv_value(f, (double)r->sigma, 2);
    fprintf(f, "%u,%u,%u\n", r->used, r->rejected, r->missing);
    if(fflush(f) != 0 || file_sync(f) != 0)
        snprintf(g.timed_err, sizeof(g.timed_err), "WRITE FAILED %s: %s", g.timed_name, strerror(errno));
}

// Closes the session's results file.
static void timed_close(void) {
    if(g.timed_file) fclose(g.timed_file);
    g.timed_file = NULL;
}

// Ends the timed average over conversions timed_start_n .. timed_end_n - 1 (NaN = missing).
// Each conversion's residual is its distance from the median of its received
// neighbours within +-BLIP_HALF; the noise sigma is 1.4826 x the median absolute
// residual; conversions more than blip_k sigma away are rejected as blips.
static void timed_finish(void) {
    g.timed_on = false;
    size_t count = g.timed_end_n - g.timed_start_n;
    const float* x = g.conv.v + g.timed_start_n;
    float* residual = malloc(count * sizeof(float));
    float* scratch = malloc(count * sizeof(float));
    float neighbours[2 * BLIP_HALF + 1];
    size_t received = 0;
    for(size_t index = 0; index < count; index++) {
        if(isnan(x[index])) continue;
        size_t lo = index > BLIP_HALF ? index - BLIP_HALF : 0, hi = index + BLIP_HALF, nnear = 0;
        for(size_t other = lo; other <= hi && other < count; other++)
            if(!isnan(x[other])) neighbours[nnear++] = x[other];
        residual[index] = x[index] - median(neighbours, nnear);
        scratch[received++] = fabsf(residual[index]);
    }
    Timed r = {.len_s = g.timed_s, .missing = (unsigned)(count - received)};
    snprintf(r.time, sizeof(r.time), "%s", g.timed_time);
    r.mean = r.sd = NAN;
    if(received) {
        r.sigma = 1.4826f * median(scratch, received);
        // Mean and sample sd of the conversions kept
        double sum = 0, sum2 = 0;
        for(size_t index = 0; index < count; index++) {
            if(isnan(x[index])) continue;
            if(r.sigma > 0 && fabsf(residual[index]) > (float)g.blip_k * r.sigma) {
                r.rejected++;
                continue;
            }
            r.used++;
            double value = (double)x[index];
            sum += value;
            sum2 += value * value;
        }
        if(r.used) r.mean = (float)(sum / r.used);
        if(r.used > 1) r.sd = (float)sqrt(fmax(0, (sum2 - sum * sum / r.used) / (r.used - 1)));
    }
    free(residual);
    free(scratch);
    if(g.nresults == g.results_cap) {
        g.results_cap = g.results_cap ? g.results_cap * 2 : 64;
        g.results = realloc(g.results, g.results_cap * sizeof(Timed));
    }
    g.results[g.nresults++] = r;
    timed_save(&r);
    beep();
}

// Starts a timed average with the next conversion.
static void timed_start(void) {
    g.timed_start_n = g.last_n + 1;
    g.timed_end_n = g.timed_start_n + (unsigned long)g.timed_s * RUN_SPS;
    time_t t = time(NULL);
    strftime(g.timed_time, sizeof(g.timed_time), "%Y-%m-%d %H:%M:%S", localtime(&t));
    g.timed_on = true;
}

// @v: one conversion. Builds the 1 s means as run.c does (all 20 codes of
// second n / 20); a second with a conversion missing stays a gap.
static void on_conversion(const char* line) {
    char mode;
    unsigned long n;
    long code;
    if(sscanf(line, "@v,%c,%lu,%ld", &mode, &n, &code) != 3) return;
    if(g.crec && mode == 'c') return; // from the continuous session before the recording
    g.last_code = (float)code;
    g.last_n = n;
    if(g.raw || g.scr == ScrTimed) series_set(&g.conv, n, (float)code);
    if(g.scr == ScrTimed && g.timed_on && n + 1 >= g.timed_end_n) timed_finish();
    unsigned long sec = n / RUN_SPS;
    if(sec != g.acc_sec) {
        g.acc_sec = sec;
        g.acc = 0;
        g.acc_n = 0;
    }
    g.acc += (double)code;
    if(++g.acc_n == RUN_SPS) {
        g.sec_mean = (float)(g.acc / RUN_SPS);
        series_set(&g.live, sec, g.sec_mean);
    }
}

static void on_file_line(const char* line, size_t len) {
    if(g.dump) {
        fwrite(line, 1, len, g.dump);
        return;
    }
    if(!g.file) return;
    fwrite(line, 1, len, g.file);
    unsigned long n;
    if(sscanf(line, "# event,%lu,", &n) == 1 && strstr(line, "confirmed")) series_mark(&g.live, n / RUN_SPS);
}

static void on_line(const char* line, size_t len) {
    if(line[0] != '@') {
        on_file_line(line, len);
    } else if(strncmp(line, "@v,", 3) == 0) {
        on_conversion(line);
    } else if(strncmp(line, "@s,", 3) == 0) {
        on_status(line);
    } else if(strncmp(line, "@state,", 7) == 0) {
        on_state(line);
    } else if(strncmp(line, "@sum,", 5) == 0) {
        if(recording_screen()) {
            if(g.scr == ScrRun) beep();
            on_sum(line);
        }
    } else if(strncmp(line, "@dump,end", 9) == 0 || strncmp(line, "@dump,fail", 10) == 0) {
        if(g.dump) on_dump_end(line);
    } else if(strncmp(line, "@temp,", 6) == 0) {
        g.temp = strtof(line + 6, NULL);
    } else if(strncmp(line, "@check,", 7) == 0) {
        snprintf(g.check, sizeof(g.check), "%.*s", (int)strcspn(line, "\n"), line);
        g.nhints = -1; // filled in by the wiring screen
    } else if((strncmp(line, "@err,args", 9) == 0 || strncmp(line, "@err,unknown", 12) == 0) && recording_screen() &&
              !g.have_st) {
        if(g.file) { // nothing was recorded
            close_unsaved();
            char p[600];
            path(p, sizeof(p), "unsaved.csv");
            remove(p);
        }
        set_error("The Pico rejected the command (%.*s). Its firmware is probably older than this app: "
                  "reflash apps/catem_pico.",
                  (int)strcspn(line, "\n"), line);
    } else if(strncmp(line, "@err,adc,", 9) == 0) {
        if(g.file) {
            close_unsaved();
            char p[600];
            path(p, sizeof(p), "unsaved.csv");
            remove(p); // holds no samples
        }
        set_error("ADC configuration readback %.11s, expected 01 04 50 02. See Wiring (4).", line + 9);
    } else if(strncmp(line, "@err,busy", 9) == 0 && (g.scr == ScrRun || g.scr == ScrCont || g.scr == ScrTimed)) {
        set_error("The Pico is busy (%.*s).", (int)strcspn(line + 10, "\n"), line + 10);
    }
}

// Handles every complete line in the input buffer.
static void parse_lines(void) {
    size_t start = 0;
    for(size_t i = 0; i < g.in_len; i++) {
        if(g.in[i] != '\n') continue;
        char line[1024];
        size_t len = i + 1 - start;
        if(len < sizeof(line)) {
            memcpy(line, g.in + start, len);
            line[len] = 0;
            on_line(line, len);
        }
        start = i + 1;
    }
    memmove(g.in, g.in + start, g.in_len - start);
    g.in_len -= start;
    if(g.in_len == sizeof(g.in)) g.in_len = 0; // no newline in 16 KB: not our data
}

static void serial_poll(void) {
    while(connected()) {
        parse_lines(); // first, for a reply left in the buffer by pico_open()
        long k = com_read(g.com, g.in + g.in_len, sizeof(g.in) - g.in_len);
        if(k < 0) { // the port failed: unplugged or the Pico restarted
            pico_close();
            g.next_try = now_s() + 1;
            return;
        }
        if(k == 0) break;
        g.in_len += (size_t)k;
    }
    if(g.file && now_s() - g.last_sync >= 1) {
        fflush(g.file);
        file_sync(g.file);
        g.last_sync = now_s();
    }
}

// ---------------------------------------------------------------- end of run

static void clear_pico(void) {
    if(!g.pico_holds) return;
    if(connected())
        pico_send("clear");
    else
        g.pending_clear = true;
    g.pico_holds = false;
}

// True if the file's header marks a continuous recording.
static bool file_is_continuous(const char* p) {
    FILE* f = fopen(p, "rb");
    if(!f) return false;
    char line[128];
    bool cont = false;
    for(int i = 0; i < 4 && fgets(line, sizeof(line), f); i++)
        cont |= strncmp(line, "# phases_s,continuous", 21) == 0;
    fclose(f);
    return cont;
}

static void save_run(void) {
    char src[600], dst[600], name[64];
    path(src, sizeof(src), "unsaved.csv");
    const char* kind = file_is_continuous(src) ? "cont" : "run";
    char stamp[16];
    if(g.recovered) {
        time_t t = time(NULL);
        strftime(stamp, sizeof(stamp), "%Y%m%d_%H%M%S", localtime(&t));
    } else {
        unsigned y, mo, d, h, mi, s;
        sscanf(g.start, "%u-%u-%u %u:%u:%u", &y, &mo, &d, &h, &mi, &s);
        snprintf(stamp, sizeof(stamp), "%04u%02u%02u_%02u%02u%02u", y, mo, d, h, mi, s);
    }
    for(int k = 1; k < 10; k++) { // without MOVEFILE_REPLACE_EXISTING, never overwrites an existing run
        if(k == 1)
            snprintf(name, sizeof(name), "%s_%s%s.csv", kind, stamp, g.recovered ? "_recovered" : "");
        else
            snprintf(name, sizeof(name), "%s_%s%s_%d.csv", kind, stamp, g.recovered ? "_recovered" : "", k);
        path(dst, sizeof(dst), name);
        if(MoveFileExA(src, dst, MOVEFILE_WRITE_THROUGH)) {
            clear_pico();
            snprintf(g.note, sizeof(g.note), "Saved %s", dst);
            g.scr = ScrMenu;
            return;
        }
        DWORD err = GetLastError();
        if(err != ERROR_ALREADY_EXISTS && err != ERROR_FILE_EXISTS) break;
    }
    snprintf(g.note, sizeof(g.note), "SAVE FAILED: %s", win_error());
}

static void discard_run(void) {
    char p[600];
    path(p, sizeof(p), "unsaved.csv");
    remove(p);
    clear_pico();
    snprintf(g.note, sizeof(g.note), "Run discarded");
    g.scr = ScrMenu;
}

// 1 s means of the final file, as run.c computes them (complete seconds only).
static void review_load(void) {
    series_clear(&g.rev);
    free(g.rphase);
    g.rphase = NULL;
    char p[600];
    path(p, sizeof(p), "unsaved.csv");
    FILE* f = fopen(p, "rb");
    if(!f) return;
    char line[256], ph[4], flag;
    unsigned long n, t, last_sec = (unsigned long)-1;
    double v, acc = 0;
    unsigned count = 1, cnt = 0;
    bool blocks = false; // block lines: n,t_ms,mean_code,count,phase,flag
    size_t cap = 0;
    while(fgets(line, sizeof(line), f)) {
        if(line[0] == '#') {
            if(sscanf(line, "# event,%lu,", &n) == 1 && strstr(line, "confirmed")) series_mark(&g.rev, n / RUN_SPS);
            continue;
        }
        if(strncmp(line, "n,t_ms,mean_code,count", 22) == 0) blocks = true;
        if(blocks ? sscanf(line, "%lu,%lu,%lf,%u,%3[^,],%c", &n, &t, &v, &count, ph, &flag) != 6
                  : sscanf(line, "%lu,%lu,%lf,%3[^,],%c", &n, &t, &v, ph, &flag) != 5)
            continue;
        // A block line never spans two seconds (its length divides 20)
        unsigned long sec = n / RUN_SPS;
        if(sec != last_sec) {
            acc = 0;
            cnt = 0;
            last_sec = sec;
            if(sec >= cap) {
                cap = (sec + 1) * 2;
                g.rphase = realloc(g.rphase, cap);
            }
            g.rphase[sec] = ph[1] ? ph[1] : ph[0]; // '1', 'L', '2' or 'C'
        }
        acc += v * count;
        cnt += count;
        if(cnt == RUN_SPS) series_set(&g.rev, sec, (float)(acc / RUN_SPS));
    }
    fclose(f);
}

// ---------------------------------------------------------------- terminal

static HANDLE con_in, con_out;
static DWORD con_in_saved, con_out_saved;
static UINT con_cp_saved;

static void term_restore(void) {
    fputs("\x1b[?25h\x1b[?1049l", stdout);
    fflush(stdout);
    SetConsoleMode(con_in, con_in_saved);
    SetConsoleMode(con_out, con_out_saved);
    SetConsoleOutputCP(con_cp_saved);
}

// Ctrl-C, Ctrl-Break, closing the window: put the console back and quit.
static BOOL WINAPI on_console_event(DWORD event) {
    (void)event;
    term_restore();
    ExitProcess(1);
    return TRUE;
}

// Raw keys (no line input, no echo, no QuickEdit pause), UTF-8 and VT output
// (needs Windows 10 1809 or later, or Windows Terminal).
static void term_raw(void) {
    con_in = GetStdHandle(STD_INPUT_HANDLE);
    con_out = GetStdHandle(STD_OUTPUT_HANDLE);
    if(!GetConsoleMode(con_in, &con_in_saved) || !GetConsoleMode(con_out, &con_out_saved)) {
        fprintf(stderr, "catem must run in a console window (Windows Terminal or cmd).\n");
        exit(1);
    }
    if(!SetConsoleMode(con_out, ENABLE_PROCESSED_OUTPUT | ENABLE_VIRTUAL_TERMINAL_PROCESSING |
                                    DISABLE_NEWLINE_AUTO_RETURN)) {
        fprintf(stderr, "This console has no VT support: use Windows Terminal or Windows 10 1809 or later.\n");
        exit(1);
    }
    con_cp_saved = GetConsoleOutputCP();
    SetConsoleOutputCP(CP_UTF8);
    SetConsoleMode(con_in, ENABLE_PROCESSED_INPUT | ENABLE_EXTENDED_FLAGS);
    _setmode(_fileno(stdout), _O_BINARY);
    atexit(term_restore);
    SetConsoleCtrlHandler(on_console_event, TRUE);
    fputs("\x1b[?1049h\x1b[?25l", stdout);
}

static void term_size(int* cols, int* rows) {
    CONSOLE_SCREEN_BUFFER_INFO info;
    if(GetConsoleScreenBufferInfo(con_out, &info) && info.srWindow.Right > info.srWindow.Left) {
        *cols = info.srWindow.Right - info.srWindow.Left + 1;
        *rows = info.srWindow.Bottom - info.srWindow.Top + 1;
    } else {
        *cols = 80;
        *rows = 24;
    }
}

// Keys typed since the last call, as the bytes a Mac terminal sends: Enter
// as '\r', Esc as 0x1b, arrows as ESC [ A..D. Other console events are skipped.
static size_t console_read(unsigned char* buf, size_t size) {
    size_t len = 0;
    DWORD pending = 0;
    while(len + 3 <= size && GetNumberOfConsoleInputEvents(con_in, &pending) && pending) {
        INPUT_RECORD rec;
        DWORD got = 0;
        if(!ReadConsoleInputW(con_in, &rec, 1, &got) || !got) break;
        if(rec.EventType != KEY_EVENT || !rec.Event.KeyEvent.bKeyDown) continue;
        WCHAR ch = rec.Event.KeyEvent.uChar.UnicodeChar;
        WORD vk = rec.Event.KeyEvent.wVirtualKeyCode;
        char arrow = vk == VK_UP ? 'A' : vk == VK_DOWN ? 'B' : vk == VK_RIGHT ? 'C' : vk == VK_LEFT ? 'D' : 0;
        if(arrow && !ch) {
            buf[len++] = 0x1b;
            buf[len++] = '[';
            buf[len++] = (unsigned char)arrow;
        } else if(ch > 0 && ch < 128) {
            buf[len++] = (unsigned char)ch;
        }
    }
    return len;
}

enum { KeyNone = 0, KeyUp = 1000, KeyDown, KeyLeft, KeyRight, KeyEsc };

// One key per call from a buffer, so keys that arrive together are all kept.
static int read_key(void) {
    static unsigned char c[64];
    static size_t len;
    if(len == 0) {
        len = console_read(c, sizeof(c));
        if(len == 0) return KeyNone;
    }
    int key = c[0] == '\r' ? '\n' : c[0];
    size_t used = 1;
    if(c[0] == 0x1b) {
        key = KeyEsc;
        if(len >= 3 && c[1] == '[') {
            used = 3;
            switch(c[2]) {
            case 'A': key = KeyUp; break;
            case 'B': key = KeyDown; break;
            case 'C': key = KeyRight; break;
            case 'D': key = KeyLeft; break;
            default: key = KeyNone;
            }
        }
    }
    memmove(c, c + used, len - used);
    len -= used;
    return key == KeyNone && len ? read_key() : key;
}

// Frame buffer: the whole screen is built, then written at once.
static char frame[1 << 18];
static size_t frame_len;

static void out(const char* fmt, ...) __attribute__((format(gnu_printf, 1, 2)));
static void out(const char* fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    int k = vsnprintf(frame + frame_len, sizeof(frame) - frame_len, fmt, ap);
    va_end(ap);
    if(k > 0) frame_len += (size_t)k < sizeof(frame) - frame_len ? (size_t)k : sizeof(frame) - frame_len - 1;
}

static void nl(void) {
    out("\x1b[K\r\n");
}

static float fa(float code) {
    return (float)((double)code * RUN_FA_PER_CODE);
}

// value to 2 decimals with a space between each group of three integer digits ("-12 345.67").
static void group_thousands(char* buf, size_t size, double value) {
    char plain[48];
    snprintf(plain, sizeof(plain), "%.2f", value);
    const char* digits = plain[0] == '-' ? plain + 1 : plain;
    size_t int_len = strcspn(digits, ".");
    size_t used = 0;
    if(digits != plain && used + 1 < size) buf[used++] = '-';
    for(size_t index = 0; digits[index] && used + 1 < size; index++) {
        if(index > 0 && index < int_len && (int_len - index) % 3 == 0 && used + 2 < size) buf[used++] = ' ';
        buf[used++] = digits[index];
    }
    buf[used] = 0;
}

// The bold fA readout; dashes until there is a value.
static void out_fa(float code) {
    char text[64];
    if(isnan(code))
        snprintf(text, sizeof(text), "--");
    else
        group_thousands(text, sizeof(text), (double)fa(code));
    out("  \x1b[1m%12s fA\x1b[0m", text);
}

// Braille line graph: each cell is 2 x 4 dots. px[] are ADC codes (NaN = none).
// marks[] and cursor (-1 = none) are pixel indices.
static void graph(const float* px, size_t npx, int cols, int rows, const size_t* marks, size_t nmarks, long cursor) {
    float lo = INFINITY, hi = -INFINITY;
    for(size_t i = 0; i < npx; i++) {
        if(isnan(px[i])) continue;
        if(px[i] < lo) lo = px[i];
        if(px[i] > hi) hi = px[i];
    }
    int H = rows * 4, W = cols * 2;
    static unsigned char cell[200][400];
    memset(cell, 0, sizeof(cell));
    static const unsigned char bit[4][2] = {{0x01, 0x08}, {0x02, 0x10}, {0x04, 0x20}, {0x40, 0x80}};
#define DOT(x, y) cell[(y) / 4][(x) / 2] |= bit[(y) % 4][(x) % 2]
    if(hi == lo) hi = lo + 1;
    int prev = -1;
    for(size_t i = 0; i < npx && (int)i < W; i++) {
        if(isnan(px[i])) {
            prev = -1;
            continue;
        }
        int y = (int)lroundf((hi - px[i]) / (hi - lo) * (float)(H - 1));
        int a = prev < 0 ? y : prev, b = y;
        if(a > b) {
            int t = a;
            a = b;
            b = t;
        }
        for(int yy = a; yy <= b; yy++)
            DOT((int)i, yy);
        prev = y;
    }
    for(size_t m = 0; m < nmarks; m++)
        if((int)marks[m] < W)
            for(int y = 0; y < H; y += 2)
                DOT((int)marks[m], y);
    if(cursor >= 0 && cursor < W)
        for(int y = 0; y < H; y++)
            DOT((int)cursor, y);
#undef DOT
    for(int r = 0; r < rows; r++) {
        if(r == 0 && isfinite(lo))
            out("%8.1f ", (double)fa(hi));
        else if(r == rows - 1 && isfinite(lo))
            out("%8.1f ", (double)fa(lo));
        else if(r == rows / 2)
            out("      fA ");
        else
            out("         ");
        for(int c = 0; c < cols; c++) {
            unsigned b = cell[r][c];
            out("%c%c%c", 0xE2, 0xA0 | (b >> 6), 0x80 | (b & 0x3F));
        }
        nl();
    }
}

static void mmss(char* buf, size_t size, unsigned long s) {
    snprintf(buf, size, "%lu:%02lu", s / 60, s % 60);
}

// ---------------------------------------------------------------- screens

static void header(const char* title) {
    out("\x1b[1mCATEM\x1b[0m  %s", title);
    if(connected() && g.fw_mismatch)
        out("   \x1b[31m[Pico %s: firmware does not match this app, reflash]\x1b[0m", g.port);
    else if(connected())
        out("   [Pico %s]", g.port);
    else
        out("   \x1b[31m[Pico not connected]\x1b[0m");
    nl();
}

static void draw_menu(void) {
    header("menu");
    nl();
    out("  1  Run          dark %u s / LED %u s / dark %u s, CSV %u/s", g.cfg.dark1_s, g.cfg.led_s, g.cfg.dark2_s,
        csv_rate(&g.cfg));
    nl();
    out("  2  Continuous   graph; r in it records to a file");
    nl();
    out("  3  Settings");
    nl();
    out("  4  Wiring and check");
    nl();
    out("  5  Continuous raw   every conversion, no averaging; r in it records to a file");
    nl();
    out("  6  Timed average    %u s mean with blips rejected, Enter per measurement", g.timed_s);
    nl();
    out("  q  Quit");
    nl();
    nl();
    out("  Data folder: %s", g.dir);
    nl();
    if(g.note[0]) {
        out("  %s", g.note);
        nl();
    }
}

static void draw_settings(void) {
    static const char* names[] = {"Dark 1", "LED", "Dark 2"};
    unsigned v[] = {g.cfg.dark1_s, g.cfg.led_s, g.cfg.dark2_s};
    unsigned rate = csv_rate(&g.cfg);
    char t[16], ct[16];
    header("settings");
    nl();
    for(int i = 0; i < 3; i++) {
        mmss(t, sizeof(t), v[i]);
        out("  %s %-8s %5u s  (%s)", i == g.set_row ? ">" : " ", names[i], v[i], t);
        nl();
    }
    copy_time(ct, sizeof(ct), rate);
    if(g.cfg.per_line > 1)
        out("  %s CSV rate %5u line%s/s (each the mean of %u conversions)", g.set_row == 3 ? ">" : " ", rate,
            rate == 1 ? "" : "s", g.cfg.per_line);
    else
        out("  %s CSV rate %5u lines/s (every conversion, raw)", g.set_row == 3 ? ">" : " ", rate);
    nl();
    out("  %s Timed   %5u s  (timed average, blips rejected)", g.set_row == 4 ? ">" : " ", g.timed_s);
    nl();
    out("  %s Reject  %5u sd (timed average: blip = jump > this x noise sd)", g.set_row == 5 ? ">" : " ",
        g.blip_k);
    nl();
    nl();
    out("  Longest recording the Pico copy holds (includes prompt waits):");
    nl();
    out("   ");
    for(size_t i = 0; i < N_RATES; i++) {
        copy_time(t, sizeof(t), csv_rates[i]);
        out(csv_rates[i] == rate ? "  \x1b[7m%u/s %s\x1b[0m" : "  %u/s %s", csv_rates[i], t);
    }
    nl();
    unsigned total = v[0] + v[1] + v[2];
    mmss(t, sizeof(t), total);
    nl();
    out("  Run total %s; at %u/s the Pico copy holds %s.", t, rate, ct);
    nl();
    if(total + 300 > PICO_COPY_LINES / rate) {
        out("  \x1b[33mNote: with prompt waits the run may not fit; a longer run cannot be verified.\x1b[0m");
        nl();
    }
    nl();
    out("  Up/Down select, Left/Right change, Enter or q save and back");
    nl();
}

static void wiring_hints(void) {
    unsigned r0[4], r1[4], ns, dmin, dmax;
    char pass[8];
    float temp, mean, sd;
    int to;
    g.nhints = 0;
    if(sscanf(g.check, "@check,%x %x %x %x,%x %x %x %x,%7[^,],%f,%u,%d,%u,%u,%f,%f", &r0[0], &r0[1], &r0[2], &r0[3],
              &r1[0], &r1[1], &r1[2], &r1[3], pass, &temp, &ns, &to, &dmin, &dmax, &mean, &sd) != 16)
        return;
#define HINT(...) snprintf(g.hints[g.nhints++], sizeof(g.hints[0]), __VA_ARGS__)
    bool ok = strcmp(pass, "PASS") == 0;
    bool zeros = !(r1[0] | r1[1] | r1[2] | r1[3]);
    bool ones = (r1[0] & r1[1] & r1[2] & r1[3]) == 0xFF;
    if(ok)
        HINT("\x1b[32mConfiguration readback PASS (01 04 50 02).\x1b[0m");
    if(zeros && mean == 0 && sd == 0) {
        HINT("Everything reads 0: DOUT is held low by the Pico pull-down (Bring-up Ch. 4.3).");
        HINT("Check DOUT J1.8 -> GP16 (pin 21), and board power: J1.2 +5V -> VBUS (pin 40),");
        HINT("J1.1 / J1.4 GND -> pins 38 / 23, J1.3 3V3 -> 3V3(OUT) (pin 36).");
    } else if(ones) {
        HINT("Everything reads FF: the ADC is not driving DOUT.");
        HINT("Check CS J1.5 -> GP17 (pin 22) and SCLK J1.6 -> GP18 (pin 24), and board power.");
    } else if(!ok) {
        HINT("Readback differs from 01 04 50 02: writes are not reaching the ADC intact.");
        HINT("Check DIN J1.7 -> GP19 (pin 25) and SCLK J1.6 -> GP18 (pin 24); keep the leads short.");
    }
    if(ok && (r0[0] | r0[1] | r0[2] | r0[3]))
        HINT("After reset the registers should read 00 00 00 00: RESET may not reach the ADC (DIN, CS).");
    if(ok && to > 0) HINT("%d of %u samples timed out on DRDY: check DOUT J1.8 -> GP16 (pin 21).", to, ns);
    if(ok && (dmin < 45 || dmax > 55)) HINT("Sample spacing %u-%u ms, expected 50 ms.", dmin, dmax);
    if(ok && (temp < 5 || temp > 50)) HINT("Temperature %.2f C is implausible for the bench.", (double)temp);
    if(ok && g.nhints == 1) HINT("Wiring OK.");
#undef HINT
}

static void draw_wiring(void) {
    header("wiring and check");
    nl();
    out("  Board J1          Pico 2 pin");
    nl();
    out("  1  GND            38  GND");
    nl();
    out("  2  +5V_IN         40  VBUS   (board powered from USB, Bring-up Ch. 4.1)");
    nl();
    out("  3  3V3 (VIO)      36  3V3(OUT)");
    nl();
    out("  4  GND            23  GND");
    nl();
    out("  5  CS             22  GP17");
    nl();
    out("  6  SCLK           24  GP18  SPI0 SCK");
    nl();
    out("  7  DIN            25  GP19  SPI0 TX");
    nl();
    out("  8  DOUT/DRDY      21  GP16  SPI0 RX");
    nl();
    out("  Pico pin 1 is next to the USB connector, pin 40 opposite it on the same end.");
    nl();
    nl();
    if(g.check[0]) {
        if(g.nhints < 0) wiring_hints();
        unsigned r0[4], r1[4], ns, dmin, dmax;
        char pass[8];
        float temp, mean, sd;
        int to;
        if(sscanf(g.check, "@check,%x %x %x %x,%x %x %x %x,%7[^,],%f,%u,%d,%u,%u,%f,%f", &r0[0], &r0[1], &r0[2],
                  &r0[3], &r1[0], &r1[1], &r1[2], &r1[3], pass, &temp, &ns, &to, &dmin, &dmax, &mean, &sd) == 16) {
            out("  After reset %02X %02X %02X %02X (expect 00 00 00 00)", r0[0], r0[1], r0[2], r0[3]);
            nl();
            out("  Config      %02X %02X %02X %02X (expect 01 04 50 02)  %s", r1[0], r1[1], r1[2], r1[3], pass);
            nl();
            out("  Temperature %.2f C", (double)temp);
            nl();
            out("  %u samples: %d timeouts, spacing %u-%u ms, mean %.1f codes (%.2f fA), sd %.1f codes (%.2f fA)", ns,
                to, dmin, dmax, (double)mean, (double)fa(mean), (double)sd, (double)fa(sd));
            nl();
            nl();
            for(int i = 0; i < g.nhints; i++) {
                out("  %s", g.hints[i]);
                nl();
            }
            nl();
        }
    }
    out("  c run the check (about 2 s), q back");
    nl();
}

static void draw_run(int cols, int rows) {
    char el[16], len[16];
    header(g.scr == ScrVerify ? "run ended, checking the file" : "RUN");
    if(g.have_st) {
        mmss(el, sizeof(el), g.st.elapsed_ms / 1000);
        mmss(len, sizeof(len), g.st.len_s);
        out("  Phase %-3s  %s / %s   \x1b[31m%s\x1b[0m unsaved.csv   started %s   CSV %u lines/s", g.st.phase, el,
            len, g.file ? "REC" : "   ", g.start, csv_rate(&g.run_cfg));
        nl();
        out_fa(g.sec_mean);
        out("  (1 s mean)   n %lu   gaps %lu  timeouts %lu  dropped %lu   Pico copy %lu", g.st.n, g.st.gaps,
            g.st.timeouts, g.st.dropped, g.st.stored);
        if(g.st.lost) out("  \x1b[31m(%lu lost)\x1b[0m", g.st.lost);
        nl();
    } else {
        out("  waiting for the Pico ...");
        nl();
        nl();
    }

    int gc = cols - 10, gr = rows - 7;
    if(gc > 390) gc = 390;
    if(gr > 40) gr = 40;
    if(gr < 4) gr = 4;
    size_t npx = (size_t)gc * 2;
    size_t total = g.run_cfg.dark1_s + g.run_cfg.led_s + g.run_cfg.dark2_s;
    if(g.live.n > total) total = g.live.n;
    uint32_t spp = (uint32_t)((total + npx - 1) / npx);
    if(spp == 0) spp = 1;
    static float px[800];
    RunHistory h = as_history(&g.live);
    size_t k = run_history_window(&h, 0, spp, px, npx);
    size_t marks[2];
    for(size_t i = 0; i < g.live.nmarks; i++)
        marks[i] = g.live.marks[i] / spp;
    graph(px, k, gc, gr, marks, g.live.nmarks, -1);

    if(!connected()) {
        out("  \x1b[31mPICO DISCONNECTED: the run goes on on the Pico. Reconnecting ...\x1b[0m");
    } else if(g.scr == ScrVerify) {
        out("  %s", g.note);
    } else if(g.abort_prompt) {
        out("  \x1b[1;31mAbort the run?  y = abort, any other key = continue\x1b[0m");
    } else if(g.have_st && g.st.expired && strcmp(g.st.phase, "D1") == 0) {
        out("  \x1b[1;7m Switch LED ON, then press Enter \x1b[0m   (still recording dark 1)");
    } else if(g.have_st && g.st.expired && strcmp(g.st.phase, "L") == 0) {
        out("  \x1b[1;7m Switch LED OFF, then press Enter \x1b[0m   (still recording LED)");
    } else {
        out("  a abort.  Ctrl-C quits this app; the Pico keeps recording.");
    }
    nl();
}

static void draw_cont(int cols, int rows) {
    header(g.raw ? (g.crec ? "continuous raw, RECORDING" : "continuous raw (no recording)")
                 : (g.crec ? "continuous, RECORDING" : "continuous (no recording)"));
    if(g.crec) {
        char el[16];
        mmss(el, sizeof(el), g.have_st ? g.st.n / RUN_SPS : 0);
        out("  \x1b[31m%s\x1b[0m unsaved.csv   started %s   %s   CSV %u lines/s", g.file ? "REC" : "   ", g.start, el,
            csv_rate(&g.run_cfg));
    } else {
        out("  temperature %.2f C at start", (double)g.temp);
    }
    nl();
    if(g.have_st) {
        out_fa(g.raw ? g.last_code : g.sec_mean);
        out("  (%s)   n %lu   gaps %lu  timeouts %lu", g.raw ? "latest conversion" : "1 s mean", g.st.n, g.st.gaps,
            g.st.timeouts);
        if(g.crec) out("  dropped %lu   Pico copy %lu%s", g.st.dropped, g.st.stored, g.st.lost ? "  \x1b[31m(lost)\x1b[0m" : "");
    } else {
        out("  waiting for the Pico ...");
    }
    nl();
    int gc = cols - 10, gr = rows - 6;
    if(gc > 390) gc = 390;
    if(gr > 40) gr = 40;
    if(gr < 4) gr = 4;
    size_t npx = (size_t)gc * 2;
    const Series* shown = g.raw ? &g.conv : &g.live;
    size_t start = shown->n > npx ? shown->n - npx : 0;
    static float px[800];
    RunHistory h = as_history(shown);
    size_t k = run_history_window(&h, start, 1, px, npx);
    graph(px, k, gc, gr, NULL, 0, -1);
    char per_point[48];
    if(g.raw)
        snprintf(per_point, sizeof(per_point), "1 conversion per point, last %.1f s", (double)npx / RUN_SPS);
    else
        snprintf(per_point, sizeof(per_point), "1 s per point, last %zu s", npx);
    if(!connected() && g.crec)
        out("  \x1b[31mPICO DISCONNECTED: the recording goes on on the Pico. Reconnecting ...\x1b[0m");
    else if(g.crec)
        out("  %s.  q stop recording and check the file", per_point);
    else
        out("  %s.  r record to a file (CSV %u lines/s), q stop", per_point, csv_rate(&g.cfg));
    nl();
}

// One results row: fA value with thousands grouped, or dashes.
static void out_fa_cell(float code, int width) {
    char text[64];
    if(isnan(code))
        snprintf(text, sizeof(text), "--");
    else
        group_thousands(text, sizeof(text), (double)fa(code));
    out("%*s", width, text);
}

static void draw_timed(int cols, int rows) {
    char title[48];
    snprintf(title, sizeof(title), "timed average, %u s", g.timed_s);
    header(title);
    out("  temperature %.2f C at start", (double)g.temp);
    nl();
    if(g.have_st) {
        out_fa(g.last_code);
        out("  (latest conversion)   n %lu   gaps %lu  timeouts %lu", g.st.n, g.st.gaps, g.st.timeouts);
    } else {
        out("  waiting for the Pico ...");
    }
    nl();

    // Results, newest last; as many as leave the graph at least 4 rows
    size_t shown = g.nresults;
    size_t room = rows > 14 ? (size_t)rows - 14 : 0;
    if(shown > room) shown = room;
    int gr = rows - 7 - (shown ? (int)shown + 1 : 0);
    int gc = cols - 10;
    if(gc > 390) gc = 390;
    if(gr > 40) gr = 40;
    if(gr < 4) gr = 4;

    // Graph of the conversions, with the current or last measurement window marked
    size_t npx = (size_t)gc * 2;
    size_t start = g.conv.n > npx ? g.conv.n - npx : 0;
    static float px[800];
    RunHistory h = as_history(&g.conv);
    size_t k = run_history_window(&h, start, 1, px, npx);
    size_t marks[2], nm = 0;
    if(g.timed_start_n || g.timed_end_n) {
        unsigned long edges[2] = {g.timed_start_n, g.timed_end_n};
        for(int index = 0; index < 2; index++)
            if(edges[index] >= start && edges[index] < start + npx) marks[nm++] = edges[index] - start;
    }
    graph(px, k, gc, gr, marks, nm, -1);

    if(shown) {
        out("  start      len   mean fA       sd fA   noise sd fA   used  rejected  missing");
        nl();
        for(size_t index = g.nresults - shown; index < g.nresults; index++) {
            const Timed* r = &g.results[index];
            out("  %s  %3u s", r->time + 11, r->len_s);
            out_fa_cell(r->mean, 11);
            out_fa_cell(r->sd, 12);
            out_fa_cell(r->sigma, 14);
            out("  %5u  %8u  %7u", r->used, r->rejected, r->missing);
            nl();
        }
    }
    if(g.timed_err[0])
        out("  \x1b[1;31m%s\x1b[0m", g.timed_err);
    else if(g.timed_file)
        out("  Results saved to %s/%s", g.dir, g.timed_name);
    else
        out("  Results are saved to a timed_... file from the first measurement");
    nl();
    if(!connected())
        out("  \x1b[31mPICO DISCONNECTED. Reconnecting ...\x1b[0m");
    else if(g.timed_on)
        out("  \x1b[1;7m Measuring %.1f / %u s \x1b[0m   1 conversion per point",
            (double)(g.last_n + 1 > g.timed_start_n ? g.last_n + 1 - g.timed_start_n : 0) / RUN_SPS, g.timed_s);
    else
        out("  Enter measure %u s (length in Settings), q stop.  1 conversion per point", g.timed_s);
    nl();
}

static void draw_end(void) {
    header(g.recovered ? "recovered file" : g.crec ? "continuous recording ended" : "run ended");
    nl();
    if(g.recovered) {
        out("  An unsaved run was found in %s/unsaved.csv.", g.dir);
        nl();
    } else if(g.crec) {
        out("  Continuous recording started %s, CSV %u lines/s", g.start, csv_rate(&g.run_cfg));
        nl();
    } else {
        out("  Run started %s, phases %u / %u / %u s, CSV %u lines/s", g.start, g.run_cfg.dark1_s, g.run_cfg.led_s,
            g.run_cfg.dark2_s, csv_rate(&g.run_cfg));
        nl();
    }
    out("  %s%s\x1b[0m", g.verified ? "\x1b[32m" : "\x1b[33m", g.note);
    nl();
    nl();
    if(g.discard_prompt) {
        out("  \x1b[1;31mDiscard this run for good?  y = discard, any other key = keep\x1b[0m");
    } else {
        out("  s save   d discard%s", g.recovered ? "" : "   r review the graph");
    }
    nl();
}

static size_t review_npx(int cols) {
    int gc = cols - 10;
    if(gc > 390) gc = 390;
    return (size_t)gc * 2;
}

static uint32_t review_fit(size_t npx) {
    uint32_t spp = 1;
    while(g.rev.n > npx * spp)
        spp *= 2;
    return spp;
}

static void draw_review(int cols, int rows) {
    header("review");
    size_t npx = review_npx(cols);
    size_t total_px = (g.rev.n + g.spp - 1) / g.spp;
    size_t cur_px = g.cur / g.spp;
    size_t start_px = cur_px > npx / 2 ? cur_px - npx / 2 : 0;
    if(total_px > npx && start_px > total_px - npx) start_px = total_px - npx;
    if(total_px <= npx) start_px = 0;
    size_t start_s = start_px * g.spp;

    static float px[800];
    RunHistory h = as_history(&g.rev);
    size_t k = run_history_window(&h, start_s, g.spp, px, npx);
    float v = cur_px - start_px < k ? px[cur_px - start_px] : NAN;
    char t[16];
    mmss(t, sizeof(t), (unsigned long)(cur_px * g.spp));
    char ph = g.rphase && cur_px * g.spp < g.rev.n ? g.rphase[cur_px * g.spp] : '?';
    out("  %s  phase %s  %9.2f fA   n %zu   %u s per point", t,
        ph == '1' ? "D1" : ph == 'L' ? "L" : ph == '2' ? "D2" : ph == 'C' ? "C" : "?", (double)fa(v), cur_px * g.spp * RUN_SPS, g.spp);
    nl();
    size_t marks[2], nm = 0;
    for(size_t i = 0; i < g.rev.nmarks; i++)
        if(g.rev.marks[i] >= start_s) marks[nm++] = g.rev.marks[i] / g.spp - start_px;
    int gr = rows - 4;
    if(gr > 40) gr = 40;
    if(gr < 4) gr = 4;
    graph(px, k, (int)(npx / 2), gr, marks, nm, (long)(cur_px - start_px));
    out("  Left/Right move, Up zoom in, Down zoom out, q back.  From the final file.");
    nl();
}

static void draw(void) {
    int cols, rows;
    term_size(&cols, &rows);
    frame_len = 0;
    out("\x1b[H");
    switch(g.scr) {
    case ScrMenu: draw_menu(); break;
    case ScrSettings: draw_settings(); break;
    case ScrWiring: draw_wiring(); break;
    case ScrRun:
    case ScrVerify: draw_run(cols, rows); break;
    case ScrCont: draw_cont(cols, rows); break;
    case ScrTimed: draw_timed(cols, rows); break;
    case ScrEnd: draw_end(); break;
    case ScrReview: draw_review(cols, rows); break;
    case ScrError:
        header("error");
        nl();
        out("  %s", g.err);
        nl();
        nl();
        out("  any key: back to the menu");
        nl();
        break;
    }
    out("\x1b[J");
    fwrite(frame, 1, frame_len, stdout);
    fflush(stdout);
}

// ---------------------------------------------------------------- keys

static void adjust(int dir) {
    if(g.set_row == 5) { // timed average blip threshold
        long x = (long)g.blip_k + dir;
        g.blip_k = (unsigned)(x < BLIP_K_MIN ? BLIP_K_MIN : x > BLIP_K_MAX ? BLIP_K_MAX : x);
        return;
    }
    if(g.set_row == 4) { // timed average length
        long x = (long)g.timed_s + dir * TIMED_STEP;
        g.timed_s = (unsigned)(x < TIMED_MIN ? TIMED_MIN : x > TIMED_MAX ? TIMED_MAX : x);
        return;
    }
    if(g.set_row == 3) { // CSV rate: Right = fewer lines per second
        size_t i = 0;
        while(i < N_RATES - 1 && csv_rates[i] != csv_rate(&g.cfg))
            i++;
        if(dir < 0 && i > 0) i--;
        if(dir > 0 && i < N_RATES - 1) i++;
        g.cfg.per_line = RUN_SPS / csv_rates[i];
        return;
    }
    unsigned* v[] = {&g.cfg.dark1_s, &g.cfg.led_s, &g.cfg.dark2_s};
    unsigned step = g.set_row == 1 ? LED_STEP : DARK_STEP;
    unsigned lo = g.set_row == 1 ? LED_MIN : DARK_MIN, hi = g.set_row == 1 ? LED_MAX : DARK_MAX;
    long x = (long)*v[g.set_row] + dir * (long)step;
    if(x < (long)lo) x = lo;
    if(x > (long)hi) x = hi;
    *v[g.set_row] = (unsigned)x;
}

// Returns false to quit.
static bool on_key(int key, int cols) {
    switch(g.scr) {
    case ScrMenu:
        g.note[0] = 0;
        if(key == 'q') return false;
        if((key == '1' || key == '2' || key == '4' || key == '5' || key == '6') && !connected()) {
            snprintf(g.note, sizeof(g.note), "Connect the Pico first.");
        } else if(key == '1') {
            start_run();
        } else if(key == '2' || key == '5') {
            g.crec = false;
            live_reset();
            g.raw = key == '5';
            g.scr = ScrCont;
            pico_send("cont");
        } else if(key == '6') {
            g.crec = false;
            live_reset();
            g.raw = false;
            g.timed_on = false;
            g.timed_start_n = g.timed_end_n = 0;
            g.nresults = 0;
            g.timed_err[0] = 0;
            g.scr = ScrTimed;
            pico_send("cont");
        } else if(key == '3') {
            g.scr = ScrSettings;
        } else if(key == '4') {
            g.scr = ScrWiring;
        }
        break;
    case ScrSettings:
        if(key == KeyUp && g.set_row > 0) g.set_row--;
        if(key == KeyDown && g.set_row < 5) g.set_row++;
        if(key == KeyLeft) adjust(-1);
        if(key == KeyRight) adjust(1);
        if(key == '\n' || key == 'q' || key == KeyEsc) {
            settings_save();
            g.scr = ScrMenu;
        }
        break;
    case ScrWiring:
        if(key == 'c') {
            g.check[0] = 0;
            pico_send("check");
        }
        if(key == 'q' || key == KeyEsc) g.scr = ScrMenu;
        break;
    case ScrRun:
        if(g.abort_prompt) {
            g.abort_prompt = false;
            if(key == 'y') pico_send("abort");
        } else if(key == 'a') {
            g.abort_prompt = true;
        } else if(key == '\n' && g.have_st && g.st.expired) {
            pico_send("confirm");
        }
        break;
    case ScrCont:
        if(g.crec && (key == 'q' || key == KeyEsc)) {
            pico_send("stop"); // the Pico writes the trailer, then @sum
            g.scr = ScrVerify;
        } else if(key == 'q' || key == KeyEsc) {
            pico_send("stop");
            g.scr = ScrMenu;
        } else if(key == 'r' && !g.crec) {
            start_crec();
        }
        break;
    case ScrTimed:
        if(key == '\n' && !g.timed_on && !isnan(g.last_code)) timed_start();
        if(key == 'q' || key == KeyEsc) {
            pico_send("stop");
            timed_close();
            g.scr = ScrMenu;
        }
        break;
    case ScrEnd:
        if(g.discard_prompt) {
            g.discard_prompt = false;
            if(key == 'y') discard_run();
        } else if(key == 's') {
            save_run();
        } else if(key == 'd') {
            g.discard_prompt = true;
        } else if(key == 'r' && !g.recovered) {
            review_load();
            if(g.rev.n) {
                g.spp = review_fit(review_npx(cols));
                g.cur = g.rev.n / 2;
                g.scr = ScrReview;
            }
        }
        break;
    case ScrReview:
        if(key == KeyLeft) g.cur = g.cur >= g.spp ? g.cur - g.spp : 0;
        if(key == KeyRight && g.cur + g.spp < g.rev.n) g.cur += g.spp;
        if(key == KeyUp && g.spp > 1) g.spp /= 2;
        if(key == KeyDown && g.spp < review_fit(review_npx(cols))) g.spp *= 2;
        if(key == 'q' || key == KeyEsc) g.scr = ScrEnd;
        break;
    case ScrError:
        if(key != KeyNone) g.scr = ScrMenu;
        break;
    case ScrVerify:
        break;
    }
    return true;
}

// ---------------------------------------------------------------- main

// The user's Documents folder (it may be under OneDrive), in the ANSI code
// page that the file calls use; false if Windows cannot say.
static bool documents_dir(char* out_dir, size_t size) {
    static const GUID documents = {0xFDD39AD0, 0x238F, 0x46AF, {0xAD, 0xB4, 0x6C, 0x85, 0x48, 0x03, 0x69, 0xC7}};
    PWSTR wide = NULL;
    bool ok = SHGetKnownFolderPath(&documents, 0, NULL, &wide) == S_OK &&
              WideCharToMultiByte(CP_ACP, 0, wide, -1, out_dir, (int)size, NULL, NULL) > 0;
    CoTaskMemFree(wide);
    return ok;
}

int main(int argc, char** argv) {
    char docs[MAX_PATH];
    if(argc == 3 && strcmp(argv[1], "-d") == 0)
        snprintf(g.dir, sizeof(g.dir), "%s", argv[2]);
    else if(argc == 1 && documents_dir(docs, sizeof(docs)))
        snprintf(g.dir, sizeof(g.dir), "%s/catem_runs", docs);
    else if(argc == 1)
        snprintf(g.dir, sizeof(g.dir), "%s/Documents/catem_runs", getenv("USERPROFILE"));
    else {
        fprintf(stderr, "usage: %s [-d data_folder]\n", argv[0]);
        return 2;
    }
    _mkdir(g.dir);
    settings_load();

    // Keeps Windows from sleeping while the app runs (caffeinate -i on the Mac)
    SetThreadExecutionState(ES_CONTINUOUS | ES_SYSTEM_REQUIRED);

    char p[600];
    path(p, sizeof(p), "unsaved.csv");
    struct stat sb;
    if(stat(p, &sb) == 0) { // until the Pico says otherwise, a recovered file
        g.recovered = true;
        go_end(false, "Not checked against the Pico");
    }

    term_raw();
    if(pico_open()) serial_poll();
    double last_draw = 0;
    for(;;) {
        if(!connected() && now_s() >= g.next_try) {
            g.next_try = now_s() + 1;
            if(pico_open()) serial_poll();
        }
        WaitForSingleObject(con_in, 10); // a key, or 10 ms for the serial data
        serial_poll();
        int cols, rows, key;
        term_size(&cols, &rows);
        while((key = read_key()) != KeyNone)
            if(!on_key(key, cols)) {
                close_unsaved();
                timed_close();
                return 0;
            }
        if(now_s() - last_draw >= 0.2) {
            draw();
            last_draw = now_s();
        }
    }
}
