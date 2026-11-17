cmake_minimum_required(VERSION 3.13)

set(CMAKE_C_STANDARD 11)
set(CMAKE_EXPORT_COMPILE_COMMANDS ON)

# == DO NOT EDIT THE FOLLOWING LINES for the Raspberry Pi Pico VS Code Extension to work ==
if(WIN32)
    set(USERHOME $ENV{USERPROFILE})
else()
    set(USERHOME $ENV{HOME})
endif()
set(sdkVersion 2.3.0)
set(toolchainVersion 14_2_Rel1)
set(picotoolVersion 2.3.0)
set(picoVscode ${USERHOME}/.pico-sdk/cmake/pico-vscode.cmake)
if (EXISTS ${picoVscode})
    include(${picoVscode})
endif()
# ====================================================================================
set(PICO_BOARD pico2 CACHE STRING "Board type")

include(pico_sdk_import.cmake)

project(catem_pico C CXX ASM)

pico_sdk_init()

# The shared run core (apps/catem_core), used unchanged (SENSOR_APP.md Ch. 7.1)
set(RUN_CORE ${CMAKE_CURRENT_LIST_DIR}/../catem_core)
set(APP_SOURCES main.c ads1220.c store.c ${RUN_CORE}/run.c)

add_executable(catem_pico ${APP_SOURCES})
target_include_directories(catem_pico PRIVATE ${RUN_CORE})
target_link_libraries(catem_pico pico_stdlib hardware_spi)
# Same warnings as the Flipper build, on the app sources only (not the SDK)
set_source_files_properties(${APP_SOURCES} PROPERTIES COMPILE_OPTIONS
    "-Wall;-Wextra;-Werror;-Wdouble-promotion;-fsingle-precision-constant")

pico_enable_stdio_usb(catem_pico 1)
pico_enable_stdio_uart(catem_pico 0)

pico_add_extra_outputs(catem_pico)
