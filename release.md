# Releases

The GUI and the ESP firmware are released separately, each by a GitHub Actions workflow that runs when a pull request is merged into `main`:

| | GUI | Firmware |
|---|---|---|
| Workflow | `.github/workflows/gui-release.yml` | `.github/workflows/firmware-release.yml` |
| Runs when the merged PR changed | `catem_universal/**` | `esp_firmware/**` |
| Branch name | `X.Y.Z` (e.g. `3.2.0`) | `fw-X.Y.Z` (e.g. `fw-3.2.2`) |
| Tag | `vX.Y.Z` | `fw-vX.Y.Z` |
| Where the version lives | the branch name; injected at build with `-X main.appVersion` | `FIRMWARE_VERSION` in `esp_firmware/main/optical.h`, set by hand, must match the branch |
| Assets | `catem_universal_windows_amd64.exe`, `catem_universal_darwin_arm64`, `checksums.txt` | `catem_esp_firmware.bin`, `checksums.txt` |
| Who picks it up | the GUI's self-updater (from v3.1.0) | the GUI's firmware updater (from v3.2.0), on a board connected over USB |

Do not tag a version by hand before merging: an existing tag stops the workflow with no release.

## 1. GUI only

1. Branch from an up-to-date `main`, named after the new version:
   ```
   git switch main && git pull
   git switch -c 3.2.1
   ```
2. Change `catem_universal/` only (no `esp_firmware/` changes in this branch).
3. Check locally, inside `catem_universal`:
   ```
   go vet ./...
   go test ./...
   go build -ldflags "-H windowsgui -X main.appVersion=3.2.1" -o catem_universal.exe .
   ```
4. Commit, push, open a PR into `main` and merge it.
5. Watch the run: `gh run watch` (or the Actions tab). On success the release `v3.2.1` holds the two binaries and `checksums.txt`, and is marked Latest.
6. Running apps offer "Update to 3.2.1" at their next start.

The run fails with no release if the branch name is not `X.Y.Z`, the tag exists, or `go vet` / `go test` fails. Fix it, then push to a new branch with the same name and merge again (the tag was not created).

If the workflow cannot run, by hand inside `catem_universal`:
```
GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui -X main.appVersion=3.2.1" -o catem_universal_windows_amd64.exe .
GOOS=darwin GOARCH=arm64 go build -ldflags "-X main.appVersion=3.2.1" -o catem_universal_darwin_arm64 .
shasum -a 256 catem_universal_windows_amd64.exe catem_universal_darwin_arm64 > checksums.txt
gh release create v3.2.1 catem_universal_windows_amd64.exe catem_universal_darwin_arm64 checksums.txt
```

## 2. Firmware only

1. Branch from an up-to-date `main`, named `fw-` plus the new firmware version:
   ```
   git switch main && git pull
   git switch -c fw-3.2.2
   ```
2. Change `esp_firmware/` only (no `catem_universal/` changes in this branch).
3. Bump the version in `esp_firmware/main/optical.h` to match the branch, as a plain X.Y.Z (no suffix). The GUI shows the heater controls for every firmware from 3.2.1 on; earlier ESP firmware (`3.0.0+heater`, `3.2.0+heater`) is obsolete and only gets the firmware update offered.
   ```
   #define FIRMWARE_VERSION "3.2.2"
   ```
4. Build locally inside `esp_firmware` (zero warnings) and test on a spare board:
   ```
   idf.py build
   ```
5. Commit, push, open a PR into `main` and merge it.
6. Watch the run: `gh run watch`. On success the release `fw-v3.2.2` holds `catem_esp_firmware.bin` and `checksums.txt`. It is not marked Latest, so the repository's Latest stays the GUI.
7. A GUI (v3.2.1 or later) connected to an older board over USB shows "Update firmware to 3.2.2"; it works while nothing runs.

The run fails with no release if the branch name is not `fw-X.Y.Z`, the tag exists, `FIRMWARE_VERSION` does not match the branch, or the build fails.

The GUI writes only the app image (offset 0x10000); the bootloader, partition table and NVS (calibration, learned models) stay. So:
- A change to the partition table or bootloader cannot ship this way; such boards need `idf.py flash`.
- A board that still runs the Arduino build needs `idf.py erase-flash` and `idf.py flash` once; it then starts uncalibrated (see `CLAUDE.md`).

If the workflow cannot run, by hand inside `esp_firmware` after `idf.py build`:
```
cp build/catem_esp.bin catem_esp_firmware.bin
shasum -a 256 catem_esp_firmware.bin > checksums.txt
gh release create fw-v3.2.2 catem_esp_firmware.bin checksums.txt --latest=false
```
The asset name must stay exactly `catem_esp_firmware.bin`.

## 3. GUI and firmware together

There is no single combined release: one branch that changes both `catem_universal/` and `esp_firmware/` starts both workflows, and its name fits only one of them, so the other run fails. Release the two as two pull requests, firmware first:

1. **Firmware:** follow section 2 (`fw-3.2.2`, bump `FIRMWARE_VERSION`), merge, and wait for the `fw-v3.2.2` release.
2. **GUI:** follow section 1 (`3.3.0`), branched from `main` *after* the firmware merge, merge, and wait for the `v3.3.0` release.

Firmware first, so the new GUI finds the matching firmware release as soon as it starts and offers it to older boards. If the new GUI needs a command that only the new firmware has, it must handle older firmware until the board is updated: the firmware update is offered, never forced. The exception is a firmware change in how the GUI recognises the board (firmware 3.2.1 dropped the `+heater` suffix): then the GUI goes first, so it knows the new firmware before any board runs it.
