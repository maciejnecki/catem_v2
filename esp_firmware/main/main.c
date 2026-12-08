// CATEM ESP32-C6 firmware 3.0.0: the block heater (heater.c) and the optical
// acquisition (optical.c) on control board rev 2.8, in one ESP-IDF
// application. The host (catem_universal) connects by the native USB port or
// Bluetooth LE; every line goes to both (io.h).
//
// Tasks: the main task runs the heater (commands, controller, cycle) at
// priority 1 and yields 1 ms per pass; the optical task streams the light
// detector at priority 5; io.c's input (2) and output (3) tasks move the
// text; NimBLE runs its own host task.

#include "ble_link.h"
#include "commands.h"
#include "config.h"
#include "cycle.h"
#include "devkit_led.h"
#include "driver/usb_serial_jtag.h"
#include "esp_err.h"
#include "heater.h"
#include "io.h"
#include "nvs_flash.h"
#include "optical.h"
#include "outputs.h"
#include "pressure.h"
#include "room.h"
#include "spi_bus.h"
#include "timebase.h"

// How long boot waits for a USB host before it prints the banner, ms
#define HOST_WAIT_MS 2000
#define HOST_POLL_MS 10

// NVS holds the configuration, the profiles and the radio calibration; a
// partition that is full or from another NVS version is erased.
static void storage_begin(void) {
    esp_err_t result = nvs_flash_init();
    if(result == ESP_ERR_NVS_NO_FREE_PAGES || result == ESP_ERR_NVS_NEW_VERSION_FOUND) {
        ESP_ERROR_CHECK(nvs_flash_erase());
        result = nvs_flash_init();
    }
    ESP_ERROR_CHECK(result);
}

void app_main(void) {
    // Gate driven low first. Between reset and this line the pin floats and
    // only the UCC27511's internal input pull-down (plus R10 on the MOSFET
    // gates) holds the heater off.
    heater_gate_begin();
    outputs_begin();
    devkit_led_off();

    // Both chip selects high before anything else touches the bus
    spi_bus_init();

    // Text out; a host that is already plugged in gets the boot messages
    io_begin();
    uint32_t wait_start = now_ms();
    while(!usb_serial_jtag_is_connected() && now_ms() - wait_start < HOST_WAIT_MS)
        delay_ms(HOST_POLL_MS);

    // Configuration, then the sensors; the first room reading blocks up to
    // ~1.1 s with the heater off
    storage_begin();
    config_load();
    heater_begin();
    room_begin();
    pressure_begin();

    // The host links and the optical stream
    ble_link_init();
    optical_begin();
    io_start_input();

    out_printf("\nblock_heater -- energy-budget controller\n");
    out_printf("heater OFF. 'status' to inspect, 'start' to run.\n");
    heater_status();

    // Heater loop: one command, the controller, the cycle; then 1 ms for the
    // lower-priority tasks
    for(;;) {
        commands_poll();
        heater_service();
        cycle_service();
        vTaskDelay(1);
    }
}
