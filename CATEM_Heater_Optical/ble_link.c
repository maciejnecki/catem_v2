// Bluetooth LE link, see ble_link.h. Copied unchanged from esp_firmware/main/ble_link.c.
#include "ble_link.h"

#include <stdio.h>
#include <string.h>

#include "esp_bt.h"
#include "esp_err.h"
#include "freertos/FreeRTOS.h"
#include "freertos/stream_buffer.h"
#include "host/ble_hs.h"
#include "host/util/util.h"
#include "nimble/nimble_port.h"
#include "nimble/nimble_port_freertos.h"
#include "nvs_flash.h"
#include "services/gap/ble_svc_gap.h"
#include "services/gatt/ble_svc_gatt.h"

// Transmit power for advertising and the connection: low, as a bench host is
// within a few metres (the C6 allows -15 to +20 dBm)
#define TX_POWER ESP_PWR_LVL_N12

// Advertising every 500 ms, in 0.625 ms units
#define ADV_INTERVAL 800

// Requested connection interval 80-100 ms (1.25 ms units), supervision
// timeout 4 s (10 ms units)
#define CONN_INTERVAL_MIN   64
#define CONN_INTERVAL_MAX   80
#define SUPERVISION_TIMEOUT 400

// Command bytes held until the main loop reads them
#define RECEIVED_BUFFER 256

// Buffers left free for the stack's own traffic when sending a line
#define SPARE_BUFFERS 2

// Nordic UART Service and its characteristics (UUIDs little-endian)
static const ble_uuid128_t service_uuid = BLE_UUID128_INIT(
    0x9E, 0xCA, 0xDC, 0x24, 0x0E, 0xE5, 0xA9, 0xE0, 0x93, 0xF3, 0xA3, 0xB5, 0x01, 0x00, 0x40, 0x6E);
static const ble_uuid128_t rx_uuid = BLE_UUID128_INIT(
    0x9E, 0xCA, 0xDC, 0x24, 0x0E, 0xE5, 0xA9, 0xE0, 0x93, 0xF3, 0xA3, 0xB5, 0x02, 0x00, 0x40, 0x6E);
static const ble_uuid128_t tx_uuid = BLE_UUID128_INIT(
    0x9E, 0xCA, 0xDC, 0x24, 0x0E, 0xE5, 0xA9, 0xE0, 0x93, 0xF3, 0xA3, 0xB5, 0x03, 0x00, 0x40, 0x6E);

static uint16_t tx_handle;
static volatile uint16_t conn_handle = BLE_HS_CONN_HANDLE_NONE;
static volatile bool subscribed;
static StreamBufferHandle_t received;
static uint8_t own_addr_type;

static void advertise(void);

// A host wrote to RX: its bytes are queued for the main loop.
static int access_characteristic(uint16_t conn, uint16_t attr, struct ble_gatt_access_ctxt* context, void* arg) {
    (void)conn;
    (void)attr;
    (void)arg;
    if(context->op != BLE_GATT_ACCESS_OP_WRITE_CHR) return BLE_ATT_ERR_UNLIKELY;
    static uint8_t bytes[RECEIVED_BUFFER];
    uint16_t length = 0;
    ble_hs_mbuf_to_flat(context->om, bytes, sizeof(bytes), &length);
    xStreamBufferSend(received, bytes, length, 0);
    return 0;
}

static const struct ble_gatt_svc_def services[] = {
    {
        .type = BLE_GATT_SVC_TYPE_PRIMARY,
        .uuid = &service_uuid.u,
        .characteristics =
            (struct ble_gatt_chr_def[]){
                {
                    .uuid = &rx_uuid.u,
                    .access_cb = access_characteristic,
                    .flags = BLE_GATT_CHR_F_WRITE | BLE_GATT_CHR_F_WRITE_NO_RSP,
                },
                {
                    .uuid = &tx_uuid.u,
                    .access_cb = access_characteristic,
                    .val_handle = &tx_handle,
                    .flags = BLE_GATT_CHR_F_NOTIFY,
                },
                {0},
            },
    },
    {0},
};

// Connection events: on connect the low transmit power and the long
// interval are applied; on disconnect advertising starts again.
static int gap_event(struct ble_gap_event* event, void* arg) {
    (void)arg;
    switch(event->type) {
    case BLE_GAP_EVENT_CONNECT:
        if(event->connect.status != 0) {
            advertise();
            break;
        }
        conn_handle = event->connect.conn_handle;
        esp_ble_tx_power_set_enhanced(ESP_BLE_ENHANCED_PWR_TYPE_CONN, conn_handle, TX_POWER);
        struct ble_gap_upd_params parameters = {
            .itvl_min = CONN_INTERVAL_MIN,
            .itvl_max = CONN_INTERVAL_MAX,
            .latency = 0,
            .supervision_timeout = SUPERVISION_TIMEOUT,
        };
        ble_gap_update_params(conn_handle, &parameters);
        break;
    case BLE_GAP_EVENT_DISCONNECT:
        conn_handle = BLE_HS_CONN_HANDLE_NONE;
        subscribed = false;
        advertise();
        break;
    case BLE_GAP_EVENT_SUBSCRIBE:
        if(event->subscribe.attr_handle == tx_handle) subscribed = event->subscribe.cur_notify;
        break;
    case BLE_GAP_EVENT_ADV_COMPLETE:
        advertise();
        break;
    default:
        break;
    }
    return 0;
}

// Advertises the name; the service UUID goes in the scan response, as both
// do not fit in one advertising packet.
static void advertise(void) {
    const char* name = ble_svc_gap_device_name();
    struct ble_hs_adv_fields fields = {
        .flags = BLE_HS_ADV_F_DISC_GEN | BLE_HS_ADV_F_BREDR_UNSUP,
        .name = (const uint8_t*)name,
        .name_len = (uint8_t)strlen(name),
        .name_is_complete = 1,
    };
    ble_gap_adv_set_fields(&fields);
    struct ble_hs_adv_fields response = {
        .uuids128 = &service_uuid,
        .num_uuids128 = 1,
        .uuids128_is_complete = 1,
    };
    ble_gap_adv_rsp_set_fields(&response);
    struct ble_gap_adv_params parameters = {
        .conn_mode = BLE_GAP_CONN_MODE_UND,
        .disc_mode = BLE_GAP_DISC_MODE_GEN,
        .itvl_min = ADV_INTERVAL,
        .itvl_max = ADV_INTERVAL,
    };
    ble_gap_adv_start(own_addr_type, NULL, BLE_HS_FOREVER, &parameters, gap_event, NULL);
}

// The stack is ready: the name is made from the address, then advertising starts.
static void on_sync(void) {
    ble_hs_util_ensure_addr(0);
    ble_hs_id_infer_auto(0, &own_addr_type);
    uint8_t address[6] = {0};
    ble_hs_id_copy_addr(own_addr_type, address, NULL);
    char name[16];
    snprintf(name, sizeof(name), "CATEM-%02X%02X", address[1], address[0]);
    ble_svc_gap_device_name_set(name);
    advertise();
}

static void host_task(void* parameter) {
    (void)parameter;
    nimble_port_run();
    nimble_port_freertos_deinit();
}

void ble_link_init(void) {
    // NVS holds the radio calibration data
    esp_err_t result = nvs_flash_init();
    if(result == ESP_ERR_NVS_NO_FREE_PAGES || result == ESP_ERR_NVS_NEW_VERSION_FOUND) {
        ESP_ERROR_CHECK(nvs_flash_erase());
        result = nvs_flash_init();
    }
    ESP_ERROR_CHECK(result);

    received = xStreamBufferCreate(RECEIVED_BUFFER, 1);
    ESP_ERROR_CHECK(nimble_port_init());
    esp_ble_tx_power_set(ESP_BLE_PWR_TYPE_DEFAULT, TX_POWER);
    esp_ble_tx_power_set(ESP_BLE_PWR_TYPE_ADV, TX_POWER);

    ble_hs_cfg.sync_cb = on_sync;
    ble_svc_gap_init();
    ble_svc_gatt_init();
    ESP_ERROR_CHECK(ble_gatts_count_cfg(services));
    ESP_ERROR_CHECK(ble_gatts_add_svcs(services));
    nimble_port_freertos_init(host_task);
}

int ble_link_read(char* buffer, size_t size) {
    return (int)xStreamBufferReceive(received, buffer, size, 0);
}

bool ble_link_connected(void) {
    return conn_handle != BLE_HS_CONN_HANDLE_NONE && subscribed;
}

bool ble_link_send(const char* text, size_t length) {
    if(!ble_link_connected()) return false;
    uint16_t handle = conn_handle;
    uint16_t mtu = ble_att_mtu(handle);
    if(mtu < BLE_ATT_MTU_DFLT) return false;
    size_t packet = mtu - 3;
    size_t packets = (length + packet - 1) / packet;
    if((size_t)os_msys_num_free() < packets + SPARE_BUFFERS) return false;

    for(size_t offset = 0; offset < length; offset += packet) {
        size_t chunk = length - offset < packet ? length - offset : packet;
        struct os_mbuf* buffer = ble_hs_mbuf_from_flat(text + offset, (uint16_t)chunk);
        if(!buffer || ble_gatts_notify_custom(handle, tx_handle, buffer) != 0) return false;
    }
    return true;
}
