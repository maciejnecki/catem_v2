// Shared SPI bus, see spi_bus.h.
#include "spi_bus.h"

#include "driver/gpio.h"
#include "driver/spi_master.h"
#include "esp_err.h"
#include "esp_rom_sys.h"
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"

#define SPI_HOST_ID SPI2_HOST
#define SPI_HZ      250000

static spi_device_handle_t device;
static SemaphoreHandle_t bus_mutex;

void spi_bus_init(void) {
    if(bus_mutex) return;
    bus_mutex = xSemaphoreCreateMutex();

    // Both chips deselected before the bus starts, so neither drives MISO
    // while the other is spoken to
    gpio_set_level(SPI_PIN_CS_ADS1220, 1);
    gpio_set_level(SPI_PIN_CS_MAX31865, 1);
    gpio_config_t chip_selects = {
        .pin_bit_mask = (1ULL << SPI_PIN_CS_ADS1220) | (1ULL << SPI_PIN_CS_MAX31865),
        .mode = GPIO_MODE_OUTPUT,
        .pull_up_en = GPIO_PULLUP_DISABLE,
        .pull_down_en = GPIO_PULLDOWN_DISABLE,
        .intr_type = GPIO_INTR_DISABLE,
    };
    ESP_ERROR_CHECK(gpio_config(&chip_selects));
    gpio_set_level(SPI_PIN_CS_ADS1220, 1);
    gpio_set_level(SPI_PIN_CS_MAX31865, 1);

    // One device for both chips: same mode and clock, chip selects by hand
    spi_bus_config_t bus = {
        .mosi_io_num = SPI_PIN_MOSI,
        .miso_io_num = SPI_PIN_MISO,
        .sclk_io_num = SPI_PIN_SCLK,
        .quadwp_io_num = -1,
        .quadhd_io_num = -1,
    };
    ESP_ERROR_CHECK(spi_bus_initialize(SPI_HOST_ID, &bus, SPI_DMA_DISABLED));

    // MISO pulled up, so a light detector that does not answer (unpowered or
    // unplugged) reads FF with DRDY timeouts instead of zeros that look valid
    gpio_pullup_en(SPI_PIN_MISO);

    spi_device_interface_config_t settings = {
        .mode = 1,
        .clock_speed_hz = SPI_HZ,
        .spics_io_num = -1,
        .queue_size = 1,
    };
    ESP_ERROR_CHECK(spi_bus_add_device(SPI_HOST_ID, &settings, &device));

    // One step below default drive on the lines that run down the J10 cable:
    // cleaner edges at its far end (board README, SPI simulation)
    gpio_set_drive_capability(SPI_PIN_SCLK, GPIO_DRIVE_CAP_1);
    gpio_set_drive_capability(SPI_PIN_MOSI, GPIO_DRIVE_CAP_1);
    gpio_set_drive_capability(SPI_PIN_CS_ADS1220, GPIO_DRIVE_CAP_1);
}

void spi_bus_lock(void) {
    xSemaphoreTake(bus_mutex, portMAX_DELAY);
}

void spi_bus_unlock(void) {
    xSemaphoreGive(bus_mutex);
}

void spi_bus_select(int cs_pin) {
    gpio_set_level(cs_pin, 0);
    esp_rom_delay_us(1);
}

void spi_bus_deselect(int cs_pin) {
    esp_rom_delay_us(1);
    gpio_set_level(cs_pin, 1);
    esp_rom_delay_us(1);
}

void spi_bus_transfer(const uint8_t* tx, uint8_t* rx, size_t length) {
    spi_transaction_t transaction = {
        .length = length * 8,
        .tx_buffer = tx,
        .rx_buffer = rx,
    };
    ESP_ERROR_CHECK(spi_device_polling_transmit(device, &transaction));
}

bool spi_bus_miso_low(void) {
    return gpio_get_level(SPI_PIN_MISO) == 0;
}
