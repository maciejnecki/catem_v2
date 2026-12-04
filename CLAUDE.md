\# CATEM + block heater (Windows only)



\## Repo layout

\- heater/Heater\_Block\_BN\_with\_Profiles\_PCB/  the heater sketch (Arduino), working version

\- esp\_firmware/                               optical firmware (ESP-IDF): ADS1220, S9705, BLE

\- catem\_universal/                            the GUI (Go, Gio)

\- catem\_pico/                                 Raspberry Pi Pico firmware, not used here



\## Hardware (ESP32-C6-DevKitC-1 on control board rev 2.8)

\- Shared SPI bus: MISO 23, MOSI 22, SCK 21. CS MAX31865 = IO20, CS ADS1220 (J10) = IO6.

\- S9705 output on IO3 (J9). TMP117 + XGZP6847D on I2C SDA 18 / SCL 1.

\- Heater gate IO10, pump IO11. Never change the heater safety limits or interlocks.



\## Build and test (run after every change)

\- Firmware, CDC on boot on:

&#x20; arduino-cli compile -b esp32:esp32:esp32c6:CDCOnBoot=cdc --warnings all CATEM\_Heater\_Optical

\- Firmware, CDC on boot off:

&#x20; arduino-cli compile -b esp32:esp32:esp32c6 --warnings all CATEM\_Heater\_Optical

&#x20; Both must show zero warnings in our own files.

\- GUI (inside catem\_universal):

&#x20; go vet ./...

&#x20; go test ./...

&#x20; go build -ldflags "-H windowsgui" -o catem\_universal.exe .



\## Rules

\- Windows only. Do not edit or run build.sh.

\- Do not edit esp\_firmware/, catem\_pico/ or the original heater sketch; the combined firmware goes in a new folder CATEM\_Heater\_Optical/.

\- Do not run arduino-cli upload or monitor unless I ask.

