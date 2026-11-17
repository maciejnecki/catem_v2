#!/bin/sh
# Builds and runs the run-core unit tests on the host (Mac).
# Same warnings as the Flipper build; clang has no -fsingle-precision-constant.
set -e
cd "$(dirname "$0")"
cc -std=c11 -Wall -Wextra -Werror -Wdouble-promotion -o /tmp/catem_test_run test_run.c ../run.c
/tmp/catem_test_run
