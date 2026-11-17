#!/bin/sh
# Builds and runs the store unit tests on the host (Mac), with the run core
# from apps/catem_core (used unchanged by the Pico build).
set -e
cd "$(dirname "$0")"
cc -std=c11 -Wall -Wextra -Werror -Wdouble-promotion -I../../catem_core \
    -o /tmp/catem_test_store test_store.c ../store.c ../../catem_core/run.c
/tmp/catem_test_store
