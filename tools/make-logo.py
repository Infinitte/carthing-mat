#!/usr/bin/env python3
"""Replace the boot splash inside resources/flash/logo.dump.

The logo partition is an Amlogic resource pack ("AML_RES!") with two 480x800
RGB565 BMPs: "bootup_spotify" (shown by u-boot on every boot, see env.txt) and
"burn_mode" (the USB flashing screen, kept as is).

Usage:
    python3 tools/make-logo.py splash.png [resources/flash/logo.dump]

splash.png is the landscape 800x480 image as it should look on the Car Thing.
The panel is portrait, so the image is rotated 90 degrees clockwise. The BMP
header of the existing splash is reused, so the new data has the same size
and the pack layout does not change. Needs Pillow.
"""

from __future__ import annotations

import binascii
import struct
import sys
from pathlib import Path

from PIL import Image

ITEM_FORMAT = "<IIIIIIIBBBB32s"
ITEM_SIZE = struct.calcsize(ITEM_FORMAT)
ITEMS_OFFSET = 0x40
SPLASH = "bootup_spotify"  # name referenced by env.txt; do not rename


def rgb565_rows(img: Image.Image) -> bytes:
    width, height = img.size
    px = img.load()
    out = bytearray()
    # Positive BMP height: rows are stored bottom-up. Rows of 480 * 2 bytes
    # are already 4-byte aligned, so there is no padding.
    for y in range(height - 1, -1, -1):
        for x in range(width):
            r, g, b = px[x, y]
            out += struct.pack("<H", ((r >> 3) << 11) | ((g >> 2) << 5) | (b >> 3))
    return bytes(out)


def main() -> None:
    if len(sys.argv) not in (2, 3):
        sys.exit(__doc__)
    png = Path(sys.argv[1])
    dump = Path(sys.argv[2] if len(sys.argv) == 3 else "resources/flash/logo.dump")
    pack = bytearray(dump.read_bytes())
    if pack[8:16] != b"AML_RES!":
        sys.exit(f"{dump} is not an Amlogic resource pack")

    count = struct.unpack_from("<I", pack, 0x14)[0]
    for i in range(count):
        offset = ITEMS_OFFSET + i * ITEM_SIZE
        fields = list(struct.unpack_from(ITEM_FORMAT, pack, offset))
        name = fields[11].rstrip(b"\0").decode()
        if name != SPLASH:
            continue
        size, start = fields[2], fields[3]
        old = bytes(pack[start : start + size])
        header_len = struct.unpack_from("<I", old, 10)[0]
        width, height = struct.unpack_from("<ii", old, 18)
        bpp = struct.unpack_from("<H", old, 28)[0]
        if (width, height, bpp) != (480, 800, 16):
            sys.exit(f"unexpected splash format {width}x{height}x{bpp}")

        img = Image.open(png).convert("RGB")
        if img.size != (800, 480):
            sys.exit(f"{png} must be 800x480, it is {img.size[0]}x{img.size[1]}")
        img = img.rotate(-90, expand=True)  # clockwise, to the portrait panel

        data = old[:header_len] + rgb565_rows(img)
        if len(data) != size:
            sys.exit(f"new splash is {len(data)} bytes, expected {size}")
        pack[start : start + size] = data
        fields[6] = binascii.crc32(data) & 0xFFFFFFFF  # dcrc
        struct.pack_into(ITEM_FORMAT, pack, offset, *fields)
        dump.write_bytes(pack)
        print(f"{dump}: replaced {SPLASH} ({size} bytes)")
        return
    sys.exit(f"{SPLASH} not found in {dump}")


if __name__ == "__main__":
    main()
