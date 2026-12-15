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
  go build -ldflags "-H windowsgui -X main.appVersion=X.Y.Z" -o catem_universal.exe .
  Without -X main.appVersion the build is "dev" and never looks for updates.

## GUI release (the app updates itself from these)
- Automatic: .github/workflows/gui-release.yml. Merging a PR that changed catem_universal/ into main releases it;
  the branch name is the version (branch 3.1.1 -> tag v3.1.1). A branch name that is not X.Y.Z, an existing tag,
  or a failing go vet / go test fails the run with no release. Do not tag the version by hand before merging.
- Tag vX.Y.Z = the GUI version (the same X.Y.Z as -X main.appVersion). Not a pre-release or draft.
- By hand (if the action cannot run), in catem_universal:
  GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui -X main.appVersion=X.Y.Z" -o catem_universal_windows_amd64.exe .
  GOOS=darwin GOARCH=arm64 go build -ldflags "-X main.appVersion=X.Y.Z" -o catem_universal_darwin_arm64 .
  shasum -a 256 catem_universal_windows_amd64.exe catem_universal_darwin_arm64 > checksums.txt
  gh release create vX.Y.Z catem_universal_windows_amd64.exe catem_universal_darwin_arm64 checksums.txt
- The asset names must stay exactly these: the updater finds them by name.

## Firmware release (the GUI offers these to a connected ESP board over USB)
- Automatic: .github/workflows/firmware-release.yml. Merging a PR that changed esp_firmware/ into main releases it;
  the branch name is fw-X.Y.Z (tag fw-vX.Y.Z) and X.Y.Z must equal FIRMWARE_VERSION in esp_firmware/main/optical.h.
  Bump FIRMWARE_VERSION in the same PR. A wrong name, an existing tag, a version mismatch or a failing build: no release.
- Keep firmware and GUI changes in separate PRs: a branch touching both trees fails one of the two release runs.
- The GUI writes only the app image (0x10000); bootloader, partition table and NVS (calibration) are kept.
  A partition table change therefore cannot ship this way: such boards need idf.py flash (and erase-flash).
- By hand (if the action cannot run), in esp_firmware after idf.py build:
  cp build/catem_esp.bin catem_esp_firmware.bin
  shasum -a 256 catem_esp_firmware.bin > checksums.txt
  gh release create fw-vX.Y.Z catem_esp_firmware.bin checksums.txt --latest=false
- The asset name must stay catem_esp_firmware.bin and must not contain windows/darwin/amd64/arm64:
  the GUI self-updater skips fw releases only because they carry no GUI binary.

## Rules
