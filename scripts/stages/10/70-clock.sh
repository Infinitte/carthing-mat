#!/bin/sh
# Install the clock_floor service, sets the system clock to a hardcoded recent time.
# There is no clock_sync: this firmware has no internet path to sync from.
cp -a "$SCRIPTS_PATH"/services/clock_floor "$ROOTFS_PATH"/etc/sv/
DEFAULT_SERVICES="${DEFAULT_SERVICES} clock_floor"
