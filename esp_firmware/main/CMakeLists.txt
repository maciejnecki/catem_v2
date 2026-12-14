idf_component_register(
    SRCS main.c devkit_led.c io.c optical.c heater.c config.c drift.c room.c pressure.c outputs.c cycle.c commands.c
         i2c_bus.c ble_link.c spi_bus.c ads1220.c max31865.c s9705.c
    INCLUDE_DIRS .
    PRIV_REQUIRES esp_driver_spi esp_driver_gpio esp_driver_usb_serial_jtag esp_driver_i2c esp_driver_ledc
                  esp_driver_pcnt esp_driver_rmt esp_timer esp_ringbuf bt nvs_flash)

# Strict warnings on the app sources only (not ESP-IDF)
target_compile_options(${COMPONENT_LIB} PRIVATE -Wall -Wextra -Werror)

# The C6 has no floating-point unit: in the drivers and the optical stream,
# every float-to-double promotion must be written out. The heater's text
# output passes floats to printf on purpose and is exempt.
set_source_files_properties(optical.c ads1220.c s9705.c spi_bus.c max31865.c ble_link.c io.c
    PROPERTIES COMPILE_OPTIONS -Wdouble-promotion)
