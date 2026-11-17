#!/bin/sh
# Builds CATEM universal on the Mac: the Mac app (catem_universal) and the
# Windows app (catem_universal.exe, cross-compiled; Gio and the serial
# library need no C compiler for Windows). Runs the unit tests first.
set -e
cd "$(dirname "$0")"

# Unit tests of the processing (filters, rejection, incremental processing)
go test ./...

# Mac app for this Mac's architecture
go build -o catem_universal .

# Windows app, 64-bit, without a console window
GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui" -o catem_universal.exe .

echo "Built $(pwd)/catem_universal and $(pwd)/catem_universal.exe"
