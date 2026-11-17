#!/bin/sh
# Builds catem.exe on Windows in the MSYS2 UCRT64 shell (gcc from
# 'pacman -S mingw-w64-ucrt-x86_64-gcc'), with the run core
# (apps/catem_core) and the store / CRC-32 code (apps/catem_pico), both
# used unchanged. The .exe runs standalone in Windows Terminal.
set -e
cd "$(dirname "$0")"

# Use the shared files next to catem.c when the folder was packed by pack.sh,
# otherwise use them from their home folders in apps/
if [ -f run.c ] && [ -f store.c ]; then
    SHARED_INCLUDES="-I."
    SHARED_SOURCES="store.c run.c"
else
    SHARED_INCLUDES="-I../catem_core -I../catem_pico"
    SHARED_SOURCES="../catem_pico/store.c ../catem_core/run.c"
fi

# Compile and link the standalone executable
gcc -std=c11 -O2 -Wall -Wextra -Werror -Wdouble-promotion -D__USE_MINGW_ANSI_STDIO=1 -static \
    $SHARED_INCLUDES \
    -o catem.exe catem.c $SHARED_SOURCES -lsetupapi -lshell32 -lole32 -luser32 -ladvapi32
