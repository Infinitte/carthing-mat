# mat firmware

**mat** (Music Assistant Thing) turns a Spotify Car Thing into a Music
Assistant remote. It needs no internet: it talks Bluetooth to Home Assistant,
directly or through an ESPHome `bluetooth_proxy`.

You also need the Home Assistant integration:
[carthing-ma](https://github.com/Infinitte/carthing-ma).

## Download

Prebuilt zips are on the [Releases](https://github.com/Infinitte/carthing-ma-firmware/releases) page.

## Building

Requirements: Docker and [`just`](https://github.com/casey/just).

```
just docker-qemu   # once, on non-arm hosts
just docker-run
```

The flashable zip lands in `output/carthing_ma_firmware_<version>.zip`.

## Flashing

Open [Terbium](https://terbium.app) in Chrome or Edge, hold buttons 1 + 4 while
plugging in the Car Thing, choose **Local archive** and select the zip.

## Pairing

On first boot the Car Thing shows a pairing screen, and Home Assistant
discovers it in **Settings > Devices & services**. Press **Add**: both screens
show the same 6-digit code. Press the knob on the Car Thing, then confirm in
Home Assistant.

To unpair, hold the knob for 5 seconds on the player screen and choose
**Forget**, then remove the device in Home Assistant. A factory reset also
unpairs it.

## Controls

- **Knob**: volume. Press it for play/pause. In lists and menus, turn to move and press to choose.
- **Touch**: previous, play/pause, next, and the playlists button (needs a Music Assistant player).
- **Back**: on the player, opens the playlists; elsewhere, closes the current screen.
- **Presets 1-4**: press to play the saved playlist. Hold for 2 seconds to save the highlighted playlist (in the playlist browser) or the last playlist started from the Car Thing.
- **Top-right button**: press for the clock, hold for the restart and power-off menu.
- **Hold the knob for 5 seconds** on the player to forget the pairing.

## Security note

SSH is enabled over the USB connection as `root` / `thing`. Change
`DEFAULT_ROOT_PASSWORD` in `build.sh` before building.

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
