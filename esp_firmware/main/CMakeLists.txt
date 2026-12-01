idf_component_register(
    SRCS main.c link.c ble_link.c spi_bus.c ads1220.c max31865.c s9705.c
    INCLUDE_DIRS .
    PRIV_REQUIRES esp_driver_spi esp_driver_gpio esp_driver_usb_serial_jtag esp_timer bt nvs_flash esp_driver_pcnt)

# Strict warnings on the app sources only (not ESP-IDF)
target_compile_options(${COMPONENT_LIB} PRIVATE -Wall -Wextra -Werror -Wdouble-promotion)
