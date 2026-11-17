#!/bin/sh
# Builds the Mac app with the run core (apps/catem_core) and the store /
# CRC-32 code (apps/catem_pico), both used unchanged.
set -e
cd "$(dirname "$0")"
cc -std=c11 -O2 -Wall -Wextra -Werror -Wdouble-promotion -I../catem_core -I../catem_pico \
    -o catem catem.c ../catem_pico/store.c ../catem_core/run.c
