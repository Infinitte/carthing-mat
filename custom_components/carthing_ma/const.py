"""Constants for the Car Thing Music Assistant bridge."""

DOMAIN = "carthing_ma"

CONF_ADDRESS = "address"
CONF_KEY = "key"
CONF_MEDIA_PLAYER = "media_player"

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
