# CATEM + block heater (Windows only)

## Repo layout
- esp_firmware/                               the board firmware (ESP-IDF, C): heater + optical (ADS1220, S9705), USB and BLE
- catem_universal/                            the GUI (Go, Gio)
- CATEM_Heater_Optical/                       the Arduino version of the combined firmware: reference only, until the ESP-IDF port is compared end to end on the bench
- heater/Heater_Block_BN_with_Profiles_PCB/   the original heater sketch (Arduino): reference only
- catem_pico/                                 Raspberry Pi Pico firmware, not used here

## Hardware (ESP32-C6-DevKitC-1 on control board rev 2.8)
- Shared SPI bus: MISO 23, MOSI 22, SCK 21. CS MAX31865 = IO20, CS ADS1220 (J10) = IO6.
- S9705 output on IO3 (J9). TMP117 + XGZP6847D on I2C SDA 18 / SCL 1.
- Heater gate IO10, pump IO11. Never change the heater safety limits or interlocks.

## Build and test (run after every change)
- Firmware (ESP-IDF v5.5, inside esp_firmware):
  idf.py set-target esp32c6   (once)
  idf.py build
  Zero warnings: the app sources build with -Wall -Wextra -Werror.
- First flash of the ESP-IDF firmware on a board that ran the Arduino build: idf.py erase-flash first.
  The board then starts uncalibrated; calibration values go into PROFILE_DEFS in esp_firmware/main/config.c.
- GUI (inside catem_universal):
  go vet ./...
  go test ./...
  go build -ldflags "-H windowsgui" -o catem_universal.exe .

## Rules
- Windows only. Do not edit or run build.sh.
- Do not edit catem_pico/, CATEM_Heater_Optical/ or the original heater sketch.
- Do not run idf.py flash or monitor unless I ask.
