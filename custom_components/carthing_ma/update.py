"""Firmware update entity: shows the installed and the latest mat firmware.

The firmware is flashed over USB with Terbium, so this entity cannot install
it: it tells the user an update exists and how to apply it.
"""

from __future__ import annotations

import logging
import re
from datetime import timedelta

import aiohttp

from homeassistant.components.update import UpdateEntity, UpdateEntityFeature
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers import device_registry as dr
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.device_registry import CONNECTION_BLUETOOTH, DeviceInfo
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.entity_platform import AddEntitiesCallback
from homeassistant.helpers.event import async_track_time_interval

from .const import DOMAIN, GITHUB_REPO, RELEASES_URL, signal_firmware

_LOGGER = logging.getLogger(__package__)

CHECK_INTERVAL = timedelta(hours=12)
HOW_TO = (
    "\n\n---\n\n**How to update:** download `carthing_ma_firmware_<version>.zip` from the release, "
    "open [Terbium](https://terbium.app) in Chrome or Edge, hold buttons 1 + 4 while plugging the "
    "Car Thing into your computer, choose **Local archive** and select the zip. The pairing is kept."
)


def _version_tuple(version: str | None) -> tuple[int, ...] | None:
    if not version:
        return None
    try:
        return tuple(int(part) for part in version.split("-")[0].split("."))
    except ValueError:
        return None  # dev builds such as dev-abc1234


async def async_setup_entry(
    hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback
) -> None:
    async_add_entities([FirmwareUpdate(hass, entry)])


_FIRMWARE_ASSET = re.compile(r"carthing_ma_firmware_v?(.+)\.zip")


def _firmware_version(release: dict) -> str | None:
    """Version of the firmware in a release, from its zip's name.

    A release that only changes the integration reuses the previous firmware
    zip under its original name, so the tag alone would offer a firmware
    update that changes nothing.
    """
    for asset in release.get("assets") or ():
        match = _FIRMWARE_ASSET.fullmatch(str(asset.get("name") or ""))
        if match:
            return match.group(1)
    tag = str(release.get("tag_name") or "")
    return (tag[1:] if tag.startswith("v") else tag) or None


def _sw_version(version: str | None, protocol: int | None) -> str | None:
    """Device page version: the firmware and the protocol it speaks."""
    if not version:
        return None
    return f"{version} (protocol {protocol})" if protocol else version


class FirmwareUpdate(UpdateEntity):
    """The Car Thing's firmware against the latest GitHub release."""

    _attr_has_entity_name = True
    _attr_translation_key = "firmware"
    _attr_title = "mat firmware"
    _attr_supported_features = UpdateEntityFeature.RELEASE_NOTES
    _attr_release_url = RELEASES_URL

    def __init__(self, hass: HomeAssistant, entry: ConfigEntry) -> None:
        self._entry = entry
        self._bridge = entry.runtime_data
        address = self._bridge.address
        self._attr_unique_id = f"{address}_firmware"
        self._attr_device_info = DeviceInfo(
            identifiers={(DOMAIN, address)},
            connections={(CONNECTION_BLUETOOTH, address)},
            name=entry.title,
            manufacturer="Spotify",
            model="Car Thing (mat firmware)",
        )
        self._latest: str | None = None
        self._notes: str | None = None

    async def async_added_to_hass(self) -> None:
        self.async_on_remove(
            async_dispatcher_connect(
                self.hass, signal_firmware(self._entry.entry_id), self._on_firmware
            )
        )
        self.async_on_remove(
            async_track_time_interval(self.hass, self._check, CHECK_INTERVAL)
        )
        await self._check()

    @callback
    def _on_firmware(self) -> None:
        device = dr.async_get(self.hass).async_get_device(identifiers={(DOMAIN, self._bridge.address)})
        if device is not None:
            dr.async_get(self.hass).async_update_device(
                device.id, sw_version=_sw_version(self._bridge.firmware_version, self._bridge.firmware_protocol)
            )
        self.async_write_ha_state()

    async def _check(self, _now=None) -> None:
        """Fetch the latest release from GitHub."""
        try:
            async with async_get_clientsession(self.hass).get(
                f"https://api.github.com/repos/{GITHUB_REPO}/releases/latest",
                headers={"Accept": "application/vnd.github+json"},
                timeout=aiohttp.ClientTimeout(total=15),
            ) as resp:
                resp.raise_for_status()
                release = await resp.json()
        except (aiohttp.ClientError, TimeoutError) as err:
            _LOGGER.debug("Could not check for firmware updates: %s", err)
            return
        self._latest = _firmware_version(release)
        self._notes = release.get("body") or ""
        self._attr_release_url = release.get("html_url") or RELEASES_URL
        self.async_write_ha_state()

    @property
    def installed_version(self) -> str | None:
        return self._bridge.firmware_version

    @property
    def latest_version(self) -> str | None:
        # Until GitHub answers, report no update rather than a false one.
        return self._latest or self.installed_version

    def version_is_newer(self, latest_version: str, installed_version: str) -> bool:
        latest, installed = _version_tuple(latest_version), _version_tuple(installed_version)
        if latest is None or installed is None:
            return False
        return latest > installed

    async def async_release_notes(self) -> str | None:
        return (self._notes or "") + HOW_TO
