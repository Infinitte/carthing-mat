"""Music Assistant Thing: control a Music Assistant player from a Spotify Car Thing over BLE.

The Car Thing (running the mat firmware) is a GATT peripheral. It is added from
the UI: Home Assistant discovers it over Bluetooth, the user pairs it by
comparing a 6-digit code (see pairing.py), and the bridge (bridge.py) then
keeps an authenticated link with it.
"""

from __future__ import annotations

from homeassistant.config_entries import ConfigEntry
from homeassistant.const import Platform
from homeassistant.core import HomeAssistant
from homeassistant.helpers.storage import Store

from .bridge import STORE_VERSION, CarThingBridge
from .const import CONF_ADDRESS, CONF_KEY, CONF_MEDIA_PLAYER, CONF_MEDIA_PLAYERS, DOMAIN

PLATFORMS = [Platform.UPDATE]


def players_of(entry: ConfigEntry) -> list[str]:
    """The players to control. Entries from before 0.6 have a single one."""
    players = entry.options.get(CONF_MEDIA_PLAYERS)
    if players:
        return list(players)
    return [entry.options[CONF_MEDIA_PLAYER]]


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry) -> bool:
    """Start the bridge for one paired Car Thing."""
    bridge = CarThingBridge(
        hass,
        entry.entry_id,
        entry.data[CONF_ADDRESS],
        bytes.fromhex(entry.data[CONF_KEY]),
        players_of(entry),
    )
    await bridge.async_start()
    entry.runtime_data = bridge
    await hass.config_entries.async_forward_entry_setups(entry, PLATFORMS)
    entry.async_on_unload(entry.add_update_listener(_async_options_updated))
    return True


async def async_unload_entry(hass: HomeAssistant, entry: ConfigEntry) -> bool:
    unloaded = await hass.config_entries.async_unload_platforms(entry, PLATFORMS)
    await entry.runtime_data.async_stop()
    return unloaded


async def async_remove_entry(hass: HomeAssistant, entry: ConfigEntry) -> None:
    """Delete the presets stored for this Car Thing."""
    await Store(hass, STORE_VERSION, f"{DOMAIN}.{entry.entry_id}").async_remove()


async def _async_options_updated(hass: HomeAssistant, entry: ConfigEntry) -> None:
    await hass.config_entries.async_reload(entry.entry_id)
