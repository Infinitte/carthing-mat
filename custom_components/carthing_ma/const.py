"""Constants for the Car Thing Music Assistant bridge."""

DOMAIN = "carthing_ma"

CONF_ADDRESS = "address"
CONF_KEY = "key"
CONF_MEDIA_PLAYER = "media_player"  # before 0.6: a single player
CONF_MEDIA_PLAYERS = "media_players"

SERVICE_UUID = "4d410000-6d61-4000-8000-000000000001"
CMD_UUID = "4d410001-6d61-4000-8000-000000000001"
STATE_UUID = "4d410002-6d61-4000-8000-000000000001"
AUTH_UUID = "4d410003-6d61-4000-8000-000000000001"
PAIR_UUID = "4d410004-6d61-4000-8000-000000000001"

# Largest packet we send or expect: fits the minimum ATT MTU of 23 through any
# adapter or proxy.
MAX_CHUNK = 20

# Largest attribute value allowed by the Bluetooth spec, whatever the MTU.
MAX_ATTRIBUTE = 512

# Session protocol spoken by this integration, and the oldest firmware
# protocol it still works with. Raise MIN_FIRMWARE_PROTOCOL only when a change
# cannot work with older firmware: users then get a Repairs issue and the Car
# Thing shows a banner asking for a firmware update.
#   4  framed messages, state, lists, art
#   5  hello: the Car Thing reports its firmware, protocol and features
#   6  art cache by id, players overview and prefetch of upcoming covers
PROTOCOL = 6
MIN_FIRMWARE_PROTOCOL = 4

# What a firmware that predates the hello (protocol 4) can show.
LEGACY_FEATURES = frozenset({"art", "list", "presets", "clock", "playlist"})
LEGACY_VERSION = "0.4.0"

GITHUB_REPO = "Infinitte/carthing-mat"
RELEASES_URL = f"https://github.com/{GITHUB_REPO}/releases"


def signal_firmware(entry_id: str) -> str:
    """Dispatcher signal sent when the Car Thing reports its firmware."""
    return f"{DOMAIN}_{entry_id}_firmware"
