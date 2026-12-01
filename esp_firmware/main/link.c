// Host link, see link.h.
#include "link.h"

#include "ble_link.h"
#include "driver/usb_serial_jtag.h"
#include "esp_err.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

// USB buffers in bytes
#define USB_TX_BUFFER 1024
#define USB_RX_BUFFER 256

typedef enum { LinkUsb, LinkBle } Link;

static Link active = LinkUsb;

void link_init(void) {
    usb_serial_jtag_driver_config_t usb = {.tx_buffer_size = USB_TX_BUFFER, .rx_buffer_size = USB_RX_BUFFER};
    ESP_ERROR_CHECK(usb_serial_jtag_driver_install(&usb));
    ble_link_init();
}

int link_read(char* buffer, size_t size) {
    int count = usb_serial_jtag_read_bytes(buffer, size, 0);
    if(count > 0) {
        active = LinkUsb;
        return count;
    }
    count = ble_link_read(buffer, size);
    if(count > 0) active = LinkBle;
    return count;
}

// The USB driver takes a line only if all of it fits in its buffer.
bool link_send_now(const char* text, size_t length) {
    if(active == LinkBle) return ble_link_send(text, length);
    return usb_serial_jtag_is_connected() && usb_serial_jtag_write_bytes(text, length, 0) == (int)length;
}

// Retries every millisecond until the line goes or timeout_ms has passed;
// gives up at once when the active host is not connected.
bool link_send_wait(const char* text, size_t length, unsigned timeout_ms) {
    for(unsigned waited_ms = 0; waited_ms <= timeout_ms; waited_ms++) {
        if(link_send_now(text, length)) return true;
        bool connected = active == LinkBle ? ble_link_connected() : usb_serial_jtag_is_connected();
        if(!connected) return false;
        vTaskDelay(1);
    }
    return false;
}
