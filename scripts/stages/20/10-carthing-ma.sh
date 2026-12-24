#!/bin/sh
# Install the carthing-ma daemon: BLE peripheral for Home Assistant plus the
# local UI server that Chromium shows (the UI is embedded in the binary).
CTMA_BIN="${SAVED_PWD}/carthing-ma-armv7"
CTMA_KEY="${SAVED_PWD}/carthing_ma.key"
if [ ! -f "$CTMA_BIN" ]; then
  color_echo "Missing ${CTMA_BIN}. Run 'just prepare' first." -Red
  exit 1
fi
if [ ! -f "$CTMA_KEY" ]; then
  color_echo "Missing ${CTMA_KEY}. Copy it from carthing-ma/peripheral/carthing_ma.key." -Red
  exit 1
fi
install -m 0755 "$CTMA_BIN" "$ROOTFS_PATH"/usr/bin/carthing-ma
mkdir -p "$ROOTFS_PATH"/etc/carthing-ma
install -m 0600 "$CTMA_KEY" "$ROOTFS_PATH"/etc/carthing-ma/key
echo "$IMAGE_VERSION" > "$ROOTFS_PATH"/etc/carthing-ma/version.txt
cp -a "$SCRIPTS_PATH"/services/carthing-ma "$ROOTFS_PATH"/etc/sv/
DEFAULT_SERVICES="${DEFAULT_SERVICES} carthing-ma"
