#!/bin/sh
# Colour emoji for playlist and track names. The stock image only ships
# Bitstream Vera, so emoji rendered as empty boxes. Noto Color Emoji is a CBDT
# (bitmap) font, which the stock Chromium 69 renders; it is pinned and checked.
EMOJI_TAG="v2026-09-24-unicode18_0"
EMOJI_SHA256="15671215ab769fdc7162a045d56fd7d7e477c51b04e6b3c761d914d8fdd6cc44"
EMOJI_BASE="https://raw.githubusercontent.com/googlefonts/noto-emoji/${EMOJI_TAG}/2D/fonts"
FONT_DIR="$ROOTFS_PATH"/usr/share/fonts/noto-emoji

mkdir -p "$FONT_DIR"
FONT="$CACHE_PATH/NotoColorEmoji-${EMOJI_TAG}.ttf"
if [ ! -f "$FONT" ]; then
  curl -fL -o "$FONT.tmp" "$EMOJI_BASE/NotoColorEmoji.ttf"
  mv "$FONT.tmp" "$FONT"
fi
if ! echo "$EMOJI_SHA256  $FONT" | sha256sum -c - > /dev/null 2>&1; then
  rm -f "$FONT"
  color_echo "NotoColorEmoji.ttf checksum mismatch" -Red
  exit 1
fi
install -m 0644 "$FONT" "$FONT_DIR"/NotoColorEmoji.ttf
curl -fL -o "$FONT_DIR"/LICENSE "$EMOJI_BASE/LICENSE"

# Bitmap fonts are often rejected by fontconfig (70-no-bitmaps.conf);
# acceptfont wins over rejectfont, so this keeps the emoji font usable.
# Do NOT add it to sans-serif or to the UI's font-family: it also has glyphs
# for space and digits (keycap emoji), and Chromium would then use it for
# them. Chromium falls back to it on its own for characters that Bitstream
# Vera lacks, which is only the emoji.
mkdir -p "$ROOTFS_PATH"/etc/fonts/conf.d
cat > "$ROOTFS_PATH"/etc/fonts/conf.d/05-carthing-emoji.conf << 'EOF'
<?xml version="1.0"?>
<!DOCTYPE fontconfig SYSTEM "fonts.dtd">
<fontconfig>
  <dir>/usr/share/fonts/noto-emoji</dir>
  <selectfont>
    <acceptfont>
      <pattern><patelt name="family"><string>Noto Color Emoji</string></patelt></pattern>
    </acceptfont>
  </selectfont>
</fontconfig>
EOF
