// Input and output on USB and Bluetooth LE, see io.h.
#include "io.h"

#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#include "ble_link.h"
#include "driver/usb_serial_jtag.h"
#include "esp_err.h"
#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include "freertos/ringbuf.h"
#include "freertos/task.h"
#include "optical.h"
#include "timebase.h"

// Output ring buffer, and the part of it kept free for the heater's text:
// a stream line is dropped rather than eat into it
#define RING_BYTES     12288
#define STREAM_RESERVE 3072

// USB driver buffers: transmit holds a whole status burst
#define USB_TX_BYTES 4096
#define USB_RX_BYTES 512

// How long a sink may take to make room for a heater text line before the
// line is dropped for that sink; stream lines never wait
#define TEXT_WAIT_MS 100

// Command lines waiting for the heater task
#define HEATER_QUEUE_LINES 8

// Input poll period
#define INPUT_PERIOD_MS 2

// Writer and input task priorities: above the heater task (1), below the
// optical task (5)
#define INPUT_PRIORITY  2
#define WRITER_PRIORITY 3
#define TASK_STACK      4096

// The heater's text line: a line longer than this is sent in pieces
#define OUT_LINE_BYTES 256

typedef enum { LinkUsb, LinkBle } Link;

static RingbufHandle_t ring;
static QueueHandle_t heater_lines;
static volatile Link active_link = LinkUsb;
static volatile uint32_t dropped, heater_dropped;

static void count(volatile uint32_t* counter) {
    __atomic_fetch_add(counter, 1, __ATOMIC_RELAXED);
}

uint32_t io_dropped(void) {
    return dropped;
}

void io_dropped_reset(void) {
    dropped = 0;
}

uint32_t io_heater_dropped(void) {
    return heater_dropped;
}

bool io_send(const char* text, size_t length, bool stream) {
    if(!ring || length == 0) return false;
    if(stream && xRingbufferGetCurFreeSize(ring) < STREAM_RESERVE) {
        count(&dropped);
        return false;
    }

    // One item: a kind byte ('S' stream, 'T' text), then the line
    void* item = NULL;
    if(xRingbufferSendAcquire(ring, &item, length + 1, 0) != pdTRUE || !item) {
        count(stream ? &dropped : &heater_dropped);
        return false;
    }
    char* bytes = (char*)item;
    bytes[0] = stream ? 'S' : 'T';
    memcpy(bytes + 1, text, length);
    xRingbufferSendComplete(ring, item);
    return true;
}

// USB takes the whole line or nothing (its driver refuses a line that does
// not fit). A text line may wait for room up to TEXT_WAIT_MS; with no host
// on the port the line is skipped.
static bool send_usb(const char* text, size_t length, bool stream) {
    uint32_t start_ms = now_ms();
    for(;;) {
        if(!usb_serial_jtag_is_connected()) return false;
        if(usb_serial_jtag_write_bytes(text, length, 0) == (int)length) return true;
        if(stream || now_ms() - start_ms >= TEXT_WAIT_MS) return false;
        vTaskDelay(1);
    }
}

// Bluetooth LE, with the same rules as USB.
static bool send_ble(const char* text, size_t length, bool stream) {
    uint32_t start_ms = now_ms();
    for(;;) {
        if(!ble_link_connected()) return false;
        if(ble_link_send(text, length)) return true;
        if(stream || now_ms() - start_ms >= TEXT_WAIT_MS) return false;
        vTaskDelay(1);
    }
}

// Hands each queued line to both sinks. A stream line the active link did
// not take counts as dropped.
static void writer_task(void* parameter) {
    (void)parameter;
    for(;;) {
        size_t size = 0;
        char* item = (char*)xRingbufferReceive(ring, &size, portMAX_DELAY);
        if(!item) continue;
        bool stream = item[0] == 'S';
        const char* text = item + 1;
        size_t length = size - 1;

        bool usb = send_usb(text, length, stream);
        bool ble = send_ble(text, length, stream);

        if(stream) {
            bool delivered = active_link == LinkUsb ? usb : ble;
            if(!delivered) count(&dropped);
        }
        vRingbufferReturnItem(ring, item);
    }
}

void io_begin(void) {
    usb_serial_jtag_driver_config_t usb = {.tx_buffer_size = USB_TX_BYTES, .rx_buffer_size = USB_RX_BYTES};
    ESP_ERROR_CHECK(usb_serial_jtag_driver_install(&usb));
    ring = xRingbufferCreate(RING_BYTES, RINGBUF_TYPE_NOSPLIT);
    heater_lines = xQueueCreate(HEATER_QUEUE_LINES, IO_LINE_BYTES);
    xTaskCreate(writer_task, "io_out", TASK_STACK, NULL, WRITER_PRIORITY, NULL);
}

/* ---------------- input ---------------------------------------------- */

// One line being assembled per source
typedef struct {
    char line[IO_LINE_BYTES];
    size_t length;
    bool too_long;
} Assembler;

// Strips spaces and tabs at both ends, in place.
static char* trim(char* text) {
    while(*text == ' ' || *text == '\t')
        text++;
    size_t length = strlen(text);
    while(length > 0 && (text[length - 1] == ' ' || text[length - 1] == '\t'))
        text[--length] = 0;
    return text;
}

// A whole line from a source: the optical commands go to the optical task,
// the rest to the heater. The source becomes the active link.
static void dispatch(char* line, Link source) {
    char* command = trim(line);
    if(!command[0]) return;
    active_link = source;
    if(optical_command(command)) return;
    char copy[IO_LINE_BYTES];
    snprintf(copy, sizeof(copy), "%s", command);
    if(xQueueSend(heater_lines, copy, 0) != pdTRUE) {
        static const char busy[] = "@err,busy,queue\n";
        io_send(busy, sizeof(busy) - 1, false);
    }
}

// Adds received bytes to a source's line; each LF or CR ends a line.
static void feed(Assembler* assembler, Link source, const char* bytes, int count) {
    for(int index = 0; index < count; index++) {
        char character = bytes[index];
        if(character == '\n' || character == '\r') {
            assembler->line[assembler->length] = 0;
            if(assembler->too_long) {
                static const char too_long[] = "@err,long\n";
                io_send(too_long, sizeof(too_long) - 1, false);
            } else {
                dispatch(assembler->line, source);
            }
            assembler->length = 0;
            assembler->too_long = false;
        } else if(assembler->length < sizeof(assembler->line) - 1) {
            assembler->line[assembler->length++] = character;
        } else {
            assembler->too_long = true;
        }
    }
}

// Polls both sources every INPUT_PERIOD_MS.
static void input_task(void* parameter) {
    (void)parameter;
    static Assembler usb, ble;
    char bytes[64];
    for(;;) {
        int received;
        while((received = usb_serial_jtag_read_bytes(bytes, sizeof(bytes), 0)) > 0)
            feed(&usb, LinkUsb, bytes, received);
        while((received = ble_link_read(bytes, sizeof(bytes))) > 0)
            feed(&ble, LinkBle, bytes, received);
        vTaskDelay(pdMS_TO_TICKS(INPUT_PERIOD_MS));
    }
}

void io_start_input(void) {
    xTaskCreate(input_task, "io_in", TASK_STACK, NULL, INPUT_PRIORITY, NULL);
}

bool io_take_heater_line(char* line) {
    if(!heater_lines || xQueueReceive(heater_lines, line, 0) != pdTRUE) return false;
    line[IO_LINE_BYTES - 1] = 0;
    return true;
}

/* ---------------- the heater's text output --------------------------- */

static char out_line[OUT_LINE_BYTES];
static size_t out_length;

// Adds one character; a newline or a full line queues the line.
static void out_character(char character) {
    out_line[out_length++] = character;
    if(character == '\n' || out_length == sizeof(out_line)) {
        io_send(out_line, out_length, false);
        out_length = 0;
    }
}

void out_printf(const char* format, ...) {
    char text[1024];
    va_list arguments;
    va_start(arguments, format);
    int length = vsnprintf(text, sizeof(text), format, arguments);
    va_end(arguments);
    if(length < 0) return;
    if((size_t)length >= sizeof(text)) length = sizeof(text) - 1;
    for(int index = 0; index < length; index++)
        out_character(text[index]);
}
