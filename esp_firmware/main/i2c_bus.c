// I2C bus, see i2c_bus.h.
#include "i2c_bus.h"

#include "board.h"
#include "driver/i2c_master.h"

// 100 kHz: tolerant of a cable of up to ~1 m
#define I2C_HZ 100000

// A transaction that has not finished after this fails
#define TIMEOUT_MS 20

// Pulses shorter than 7 bus-clock cycles are filtered as glitches
#define GLITCH_IGNORE_COUNT 7

// Device handles, one per address used so far
#define MAX_DEVICES 4

typedef struct {
    uint8_t address;
    i2c_master_dev_handle_t handle;
} Device;

static i2c_master_bus_handle_t bus;
static Device devices[MAX_DEVICES];
static size_t device_count;

void i2c_bus_begin(void) {
    if(bus) return;
    i2c_master_bus_config_t config = {
        .i2c_port = -1,
        .sda_io_num = PIN_I2C_SDA,
        .scl_io_num = PIN_I2C_SCL,
        .clk_source = I2C_CLK_SRC_DEFAULT,
        .glitch_ignore_cnt = GLITCH_IGNORE_COUNT,
        .flags.enable_internal_pullup = true,
    };
    if(i2c_new_master_bus(&config, &bus) != ESP_OK) bus = NULL;
}

void i2c_bus_end(void) {
    if(!bus) return;
    for(size_t index = 0; index < device_count; index++)
        i2c_master_bus_rm_device(devices[index].handle);
    device_count = 0;
    i2c_del_master_bus(bus);
    bus = NULL;
}

// The handle for an address, added to the bus on first use; NULL if the
// bus is not running or the table is full.
static i2c_master_dev_handle_t device(uint8_t address) {
    if(!bus) return NULL;
    for(size_t index = 0; index < device_count; index++)
        if(devices[index].address == address) return devices[index].handle;
    if(device_count == MAX_DEVICES) return NULL;
    i2c_device_config_t config = {
        .dev_addr_length = I2C_ADDR_BIT_LEN_7,
        .device_address = address,
        .scl_speed_hz = I2C_HZ,
    };
    i2c_master_dev_handle_t handle;
    if(i2c_master_bus_add_device(bus, &config, &handle) != ESP_OK) return NULL;
    devices[device_count].address = address;
    devices[device_count].handle = handle;
    device_count++;
    return handle;
}

bool i2c_bus_probe(uint8_t address) {
    return bus && i2c_master_probe(bus, address, TIMEOUT_MS) == ESP_OK;
}

bool i2c_bus_write(uint8_t address, const uint8_t* bytes, size_t length) {
    i2c_master_dev_handle_t handle = device(address);
    return handle && i2c_master_transmit(handle, bytes, length, TIMEOUT_MS) == ESP_OK;
}

bool i2c_bus_read_register(uint8_t address, uint8_t reg, uint8_t* bytes, size_t length) {
    i2c_master_dev_handle_t handle = device(address);
    return handle && i2c_master_transmit_receive(handle, &reg, 1, bytes, length, TIMEOUT_MS) == ESP_OK;
}
