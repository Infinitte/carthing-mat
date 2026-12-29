# Compatibility between firmware and integration

The firmware and the Home Assistant integration do not need to come from the
same release. They talk a numbered **protocol**, and they work together when
the firmware's protocol is at least the oldest one the integration accepts.

## Rule

The current integration speaks protocol 6 and works with firmware of
protocol 4 or newer.

- **Firmware older than that:** Home Assistant raises an issue in
  **Settings > Repairs** and the Car Thing shows a red banner asking for a
  firmware update.
- **Firmware newer than the integration:** it works. The integration only uses
  what it knows, and the firmware does without what the integration does not
  send.
- **In between:** each feature is turned on only when both sides support it.
  An older firmware simply does not get the newer features (see the table).

The firmware reports its version, protocol and features when it connects.
Home Assistant shows them on the Car Thing's device page, for example
`0.7.0 (protocol 6)`. Each release's notes say which protocols it carries.

## Protocols

<!-- One row per protocol. scripts/protocol.py checks it against the code. -->

| Protocol | Adds | First firmware | First integration |
|---|---|---|---|
| 4 | Framed, signed messages; player state, playlists, presets, album art | 0.4.0 | 0.4.0 |
| 5 | The Car Thing reports its firmware version, protocol and features; firmware update entity and Repairs issue | 0.5.0 | 0.5.0 |
| 6 | Cover cache, overview of every player and the next track, covers sent in advance for instant skip and player switch | 0.7.0 | 0.7.0 |

## Changing the protocol (for contributors)

When a change adds or changes a message between the two sides:

1. Raise `Protocol` in `firmware/app/proto.go` and `PROTOCOL` in
   `custom_components/carthing_ma/const.py`, and add a row to the table above.
2. Add a feature name to `Features` in `proto.go` and use the new message in
   the integration only when the firmware reports that feature. Older firmware
   then keeps working.
3. Raise `MIN_FIRMWARE_PROTOCOL` in `const.py` only when the integration can no
   longer work with older firmware. Update the rule above to match.

`scripts/protocol.py check` runs in CI and fails if the code and this page
disagree.
