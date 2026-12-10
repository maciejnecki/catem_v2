// Input and output on USB, UART and Bluetooth LE, see io.h.
#include "io.h"

#include <Arduino.h>
#include <string.h>

#include "ble_link.h"
#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include "freertos/ringbuf.h"
#include "freertos/task.h"
#include "optical.h"

// UART0 is a sink and a command source only when USB CDC On Boot is off:
// with it on, Serial is the USB port and UART0 carries the boot messages.
#if ARDUINO_USB_CDC_ON_BOOT
#define IO_UART 0
#define USB_PORT HWCDCSerial
#else
#define IO_UART 1
// The core creates the USB port's object only with CDC on boot on
static HWCDC usb_port;
#define USB_PORT usb_port
#endif

// Output ring buffer, and the part of it kept free for the heater's text:
// a stream line is dropped rather than eat into it
#define RING_BYTES    12288
#define STREAM_RESERVE 3072

// Per-sink buffers: USB holds a whole status burst; the UART drains at
// 115200 baud (11.5 kB/s), well above the stream's ~1 kB/s
#define USB_TX_BYTES  4096
#define USB_RX_BYTES  512
#define UART_TX_BYTES 2048
#define BAUD          115200

// How long a sink may take to make room for a heater text line before the
// line is dropped for that sink; stream lines never wait
#define TEXT_WAIT_MS 100

// Command lines: at most 95 characters, as in esp_firmware
#define LINE_BYTES 96
#define HEATER_QUEUE_LINES 8

// Input poll period
#define INPUT_PERIOD_MS 2

typedef enum { LinkUsb, LinkUart, LinkBle } Link;

static RingbufHandle_t ring;
static QueueHandle_t heater_lines;
static volatile Link active_link = LinkUsb;
static volatile uint32_t dropped, heater_dropped;

OutPrint Out;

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

// Each sink takes the whole line or nothing. A text line may wait for room
// up to TEXT_WAIT_MS; a sink with no host attached is skipped.
static bool send_usb(const char* text, size_t length, bool stream) {
    if(!USB_PORT) return false;
    uint32_t start = millis();
    for(;;) {
        if((size_t)USB_PORT.availableForWrite() >= length) {
            USB_PORT.write((const uint8_t*)text, length);
            return true;
        }
        if(stream || millis() - start >= TEXT_WAIT_MS) return false;
        vTaskDelay(1);
    }
}

#if IO_UART
static bool send_uart(const char* text, size_t length, bool stream) {
    uint32_t start = millis();
    for(;;) {
        if((size_t)Serial0.availableForWrite() >= length) {
            Serial0.write((const uint8_t*)text, length);
            return true;
        }
        if(stream || millis() - start >= TEXT_WAIT_MS) return false;
        vTaskDelay(1);
    }
}
#endif

static bool send_ble(const char* text, size_t length, bool stream) {
    if(!ble_link_connected()) return false;
    uint32_t start = millis();
    for(;;) {
        if(ble_link_send(text, length)) return true;
        if(stream || millis() - start >= TEXT_WAIT_MS || !ble_link_connected()) return false;
        vTaskDelay(1);
    }
}

// Hands each queued line to every sink. A stream line the active link did
// not take counts as dropped, as in esp_firmware.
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
#if IO_UART
        bool uart = send_uart(text, length, stream);
#else
        bool uart = false;
#endif
        bool ble = send_ble(text, length, stream);

        if(stream) {
            Link link = active_link;
            bool delivered = link == LinkUsb ? usb : link == LinkUart ? uart : ble;
            if(!delivered) count(&dropped);
        }
        vRingbufferReturnItem(ring, item);
    }
}

void io_begin(void) {
    USB_PORT.setTxBufferSize(USB_TX_BYTES);
    USB_PORT.setRxBufferSize(USB_RX_BYTES);
    USB_PORT.setTxTimeoutMs(0);
    USB_PORT.begin(BAUD);
#if IO_UART
    Serial0.setTxBufferSize(UART_TX_BYTES);
    Serial0.begin(BAUD);
#endif
    ring = xRingbufferCreate(RING_BYTES, RINGBUF_TYPE_NOSPLIT);
    heater_lines = xQueueCreate(HEATER_QUEUE_LINES, LINE_BYTES);
    xTaskCreate(writer_task, "io_out", 4096, NULL, 3, NULL);
}

/* ---------------- input ---------------------------------------------- */

// One line being assembled per source
typedef struct {
    char line[LINE_BYTES];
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
    char copy[LINE_BYTES];
    strncpy(copy, command, sizeof(copy) - 1);
    copy[sizeof(copy) - 1] = 0;
    if(xQueueSend(heater_lines, copy, 0) != pdTRUE) {
        static const char busy[] = "@err,busy,queue\n";
        io_send(busy, sizeof(busy) - 1, false);
    }
}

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

static void input_task(void* parameter) {
    (void)parameter;
    static Assembler usb, uart, ble;
    char bytes[64];
    for(;;) {
        int available;
        while((available = USB_PORT.available()) > 0) {
            size_t count = USB_PORT.read((uint8_t*)bytes, available < (int)sizeof(bytes) ? (size_t)available : sizeof(bytes));
            feed(&usb, LinkUsb, bytes, (int)count);
        }
#if IO_UART
        while((available = Serial0.available()) > 0) {
            size_t count = Serial0.read((uint8_t*)bytes, available < (int)sizeof(bytes) ? (size_t)available : sizeof(bytes));
            feed(&uart, LinkUart, bytes, (int)count);
        }
#else
        (void)uart;
#endif
        int count;
        while((count = ble_link_read(bytes, sizeof(bytes))) > 0)
            feed(&ble, LinkBle, bytes, count);
        vTaskDelay(pdMS_TO_TICKS(INPUT_PERIOD_MS));
    }
}

void io_start_input(void) {
    xTaskCreate(input_task, "io_in", 4096, NULL, 2, NULL);
}

bool io_takeHeaterLine(String& line) {
    char buffer[LINE_BYTES];
    if(!heater_lines || xQueueReceive(heater_lines, buffer, 0) != pdTRUE) return false;
    buffer[sizeof(buffer) - 1] = 0;
    line = buffer;
    return true;
}

/* ---------------- the heater's Serial -------------------------------- */

void OutPrint::flushLine(void) {
    if(length == 0) return;
    io_send(line, length, false);
    length = 0;
}

size_t OutPrint::write(uint8_t character) {
    line[length++] = (char)character;
    if(character == '\n' || length == sizeof(line)) flushLine();
    return 1;
}

size_t OutPrint::write(const uint8_t* buffer, size_t size) {
    for(size_t index = 0; index < size; index++)
        write(buffer[index]);
    return size;
}
