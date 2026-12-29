# Music Assistant Thing (mat)

![mat on a Car Thing](docs/mockup.png)

Turns a Spotify Car Thing into a remote for a Music Assistant player. The Car
Thing needs no internet: it talks Bluetooth to Home Assistant, directly or
through an ESPHome `bluetooth_proxy`.

This repo has both halves, released together:

- `firmware/`: the Car Thing firmware, flashed with Terbium.
- `custom_components/carthing_ma/`: the Home Assistant integration.

The firmware and the integration do not need to come from the same release:
they work together while they share a protocol, and Home Assistant tells you
when the firmware is too old. See [docs/PROTOCOL.md](docs/PROTOCOL.md).

![Playlists, clock and pairing screens](docs/screens.png)

## Install the integration

[![Open your Home Assistant instance and open this repository in HACS.](https://my.home-assistant.io/badges/hacs_repository.svg)](https://my.home-assistant.io/redirect/hacs_repository/?owner=Infinitte&repository=carthing-mat&category=integration)

With [HACS](https://hacs.xyz): open HACS, search for **Music Assistant Thing**,
download it and restart Home Assistant. The button above opens it in HACS
directly. If the search does not find it, add
`https://github.com/Infinitte/carthing-mat` as a custom repository of type
**Integration** first.

By hand: copy `custom_components/carthing_ma/` to `/config/custom_components/`
and restart Home Assistant.

Home Assistant needs a Bluetooth adapter or an ESPHome `bluetooth_proxy` in
range of the Car Thing. With a proxy, enable active connections.

## Flash the Car Thing

1. Download `carthing_ma_firmware_<version>.zip` from
   [Releases](https://github.com/Infinitte/carthing-mat/releases).
2. Open [Terbium](https://terbium.app) in Chrome or Edge.
3. Hold buttons 1 + 4 while plugging in the Car Thing, choose **Local
   archive** and select the zip.

To build the zip yourself, see [firmware/README.md](firmware/README.md).

## Pair

[![Open your Home Assistant instance and start setting up Music Assistant Thing.](https://my.home-assistant.io/badges/config_flow_start.svg)](https://my.home-assistant.io/redirect/config_flow_start/?domain=carthing_ma)

Usually you do not need this button: Home Assistant discovers the Car Thing on its own.

1. Turn on the Car Thing. On first boot it shows a pairing screen.
2. Home Assistant discovers it in **Settings > Devices & services**. Press **Add**.
3. Both screens show the same 6-digit code. Press the knob on the Car Thing,
   then submit in Home Assistant.
4. Choose one or more Music Assistant players. You can change them later in
   the integration options.

To pair it again (new Home Assistant, reinstall), hold the knob for 5 seconds
on the Car Thing, choose **Forget**, and remove the device in Home Assistant.

## Controls

- **Knob**: volume. Press it for play/pause. In lists and menus, turn to move and press to choose.
- **Playlists**: scroll with a finger or the knob; tap one to play it.
- **Touch**: previous, play/pause, next, shuffle (blue when on, shown if the player supports it), and the playlists button (needs a Music Assistant player).
- **Back**: on the player, opens the playlists; elsewhere, closes the current screen.
- **Presets 1-4**: press to play the saved playlist. Hold for 2 seconds to save the highlighted playlist (in the playlist browser) or the last playlist started from the Car Thing.
- **Swipe sideways** on the player (or tap the player name under the art) to switch between players, when you chose more than one.
- **Top-right button**: press for the clock, hold for the restart and power-off menu.
- **Hold the knob for 5 seconds** on the player to forget the pairing.

Home Assistant sends the covers of the next track and of your other players in
advance, while nothing else is going on, so skipping a track or swiping to
another player shows the new one at once. This needs firmware 0.7 or newer;
older firmware keeps working without it.

After 15 minutes paused on the player with no input, the Car Thing switches to the
clock, which moves a little every minute to avoid burning in the screen. Any
input, or playback starting, brings the player back.

### When the music source is busy

Some sources play on one player at a time, such as a Spotify account. If you
start a playlist from the Car Thing and Music Assistant refuses because another
of its players is using that source, the Car Thing stops that player and starts
the playlist again on yours. The stopped player can be one you did not choose
for the Car Thing, so the music may stop in another room. Nothing is stopped
when the source is free.

## Updates

HACS updates the integration. The firmware is flashed by hand with Terbium (the
pairing and presets are kept), and Home Assistant tells you when to:

- The Car Thing's **Firmware** entity shows the installed and the latest version,
  and appears in **Settings > Updates** when a new firmware is out.
- If an integration update ever needs a newer firmware, Home Assistant raises an
  issue in **Settings > Repairs** and the Car Thing shows a red banner.

## Security note

The firmware enables SSH over the USB connection as `root` / `thing`. Change
`DEFAULT_ROOT_PASSWORD` in `firmware/build.sh` before building your own image.

## Credits and license

Apache 2.0 (`LICENSE`). The firmware is based on the
[Mira firmware builder](https://github.com/mira-thing/mira-firmware), itself
derived from [Nocturne](https://github.com/usenocturne/nocturne). See `NOTICE`
for attribution and for the changes made here.

The bundled kernel image (`firmware/resources/kernel/boot_custom.dump`) is
**GPL-2.0** (Linux): it is Mira's patched fork of Thing Labs'/spsgsb
[kernel-common](https://github.com/thinglabsoss), shipped unmodified. Its
corresponding source is offered by the Mira project; see the
[Mira firmware README](https://github.com/mira-thing/mira-firmware#license).

Emoji use [Noto Color Emoji](https://github.com/googlefonts/noto-emoji) (SIL Open Font
License 1.1), downloaded at build time; its licence ships next to the font.

"Spotify" and "Car Thing" are trademarks of Spotify AB. This software is not
affiliated with or endorsed by Spotify AB, Mira or Music Assistant.
