# mat firmware

**mat** (Music Assistant Thing) turns a Spotify Car Thing into a Music
Assistant remote. It needs no internet: it talks BLE to Home Assistant
(directly or through an ESPHome `bluetooth_proxy`), and the `carthing_ma`
Home Assistant integration drives the `media_player`.

The Home Assistant side and the BLE protocol live in
[carthing-ma](https://github.com/Infinitte/carthing-ma).

The system is Void Linux armv7l with runit, BlueZ, and Weston plus Chromium in
kiosk mode.

## Building

Requirements: Docker and [`just`](https://github.com/casey/just).

```
just docker-qemu   # once, on non-arm hosts
just docker-run
```

The flashable zip lands in `output/carthing_ma_firmware_<version>.zip`. The
image is the same for everyone: it carries no key.

## Flashing

Open [Terbium](https://terbium.app) in Chrome or Edge, hold buttons 1 + 4 while
plugging in the Car Thing, choose **Local archive** and select the zip.

## Pairing

On first boot the Car Thing asks to be added from Home Assistant, where it
shows up as discovered once the `carthing_ma` integration is installed. Both
screens then show the same 6-digit code: confirm on the Car Thing (knob or
**Confirm**) and in Home Assistant. The key is stored on the data partition
(`/var/local/carthing-ma/key`), so a factory reset or a flash that wipes data
means pairing again.

To unpair, hold the knob for 5 seconds on the player screen and choose
**Forget**, then remove the device in Home Assistant.

## Boot splash

`tools/splash/splash.html` is the source. Render it at 800x480 to
`tools/splash/splash.png`, then:

```
python3 tools/make-logo.py tools/splash/splash.png
cp tools/splash/splash.png resources/config/background.png
```

The first command replaces the u-boot splash inside `resources/flash/logo.dump`;
the second is the Weston background shown while Chromium starts.

## Debugging

The Car Thing exposes USB networking (CDC ECM, works on macOS and Linux without
drivers; RNDIS for Windows) at `172.16.42.2`. Give the computer side of that
interface `172.16.42.1/24` and connect with SSH as `root` / `thing`.
Change `DEFAULT_ROOT_PASSWORD` in `build.sh` before building an image you keep.

## Credits and license

Based on the [Mira firmware builder](https://github.com/mira-thing/mira-firmware),
itself derived from [Nocturne](https://github.com/usenocturne/nocturne). See
`NOTICE` for attribution and for the changes made here.

This builder is **Apache 2.0** (`LICENSE`).

The bundled kernel image (`resources/kernel/boot_custom.dump`) is **GPL-2.0**
(Linux): it is Mira's patched fork of Thing Labs'/spsgsb
[kernel-common](https://github.com/thinglabsoss), shipped unmodified. Its
corresponding source is offered by the Mira project; see the
[Mira firmware README](https://github.com/mira-thing/mira-firmware#license).

"Spotify" and "Car Thing" are trademarks of Spotify AB. This software is not
affiliated with or endorsed by Spotify AB, Mira or Music Assistant.
