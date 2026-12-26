"""Config flow: discover a Car Thing over Bluetooth and pair it."""

from __future__ import annotations

import asyncio
import logging
from typing import Any

from bleak import BleakClient
from bleak.exc import BleakError
from bleak_retry_connector import BleakClientWithServiceCache, establish_connection
import voluptuous as vol

from homeassistant.components import bluetooth
from homeassistant.config_entries import ConfigEntry, ConfigFlow, ConfigFlowResult, OptionsFlow
from homeassistant.core import callback
from homeassistant.helpers.selector import EntitySelector, EntitySelectorConfig

from .const import (
    CONF_ADDRESS,
    CONF_KEY,
    CONF_MEDIA_PLAYER,
    CONF_MEDIA_PLAYERS,
    DOMAIN,
    MAX_CHUNK,
    PAIR_UUID,
    SERVICE_UUID,
)
from .pairing import STATUS_PAIRED, Pairer, PairingError, Reassembler, frame

_LOGGER = logging.getLogger(__package__)

REPLY_TIMEOUT = 10
# The user has to read the code and press the knob on the Car Thing.
CONFIRM_TIMEOUT = 60

# One or more players; on the Car Thing a sideways swipe switches between them.
PLAYER_SCHEMA = vol.Schema(
    {
        vol.Required(CONF_MEDIA_PLAYERS): EntitySelector(
            EntitySelectorConfig(domain="media_player", multiple=True)
        )
    }
)


class PairingLink:
    """BLE connection held open across the pairing steps."""

    def __init__(self, client: BleakClient) -> None:
        self.client = client
        self._rx = Reassembler()
        self._queue: asyncio.Queue[bytes] = asyncio.Queue()

    @classmethod
    async def open(cls, device) -> PairingLink:
        client = await establish_connection(
            BleakClientWithServiceCache, device, "Car Thing", max_attempts=3
        )
        if client.services.get_characteristic(PAIR_UUID) is None:
            # Probably a stale service table from an older firmware.
            await client.clear_cache()
            await client.disconnect()
            raise PairingError("the Car Thing does not offer pairing; try again")
        link = cls(client)
        try:
            await client.start_notify(PAIR_UUID, link._on_notify)
        except BleakError:
            # Stale cached handles (see bridge.py): rediscover next time.
            await client.clear_cache()
            await client.disconnect()
            raise
        return link

    def _on_notify(self, _sender, data: bytearray) -> None:
        msg = self._rx.add(bytes(data))
        if msg is not None:
            self._queue.put_nowait(msg)

    async def status(self) -> int:
        value = await self.client.read_gatt_char(PAIR_UUID)
        return value[0] if value else -1

    async def send(self, msg: bytes) -> None:
        for chunk in frame(msg, MAX_CHUNK):
            await self.client.write_gatt_char(PAIR_UUID, chunk, response=True)

    async def receive(self, timeout: float) -> bytes:
        try:
            return await asyncio.wait_for(self._queue.get(), timeout)
        except TimeoutError as err:
            raise PairingError("the Car Thing did not answer in time") from err

    async def close(self) -> None:
        try:
            await self.client.disconnect()
        except BleakError:
            pass


class CarThingConfigFlow(ConfigFlow, domain=DOMAIN):
    VERSION = 1

    def __init__(self) -> None:
        self._address: str | None = None
        self._name = "Car Thing"
        self._link: PairingLink | None = None
        self._pairer: Pairer | None = None
        self._key: bytes | None = None

    # --- Entry points ------------------------------------------------------

    async def async_step_bluetooth(
        self, discovery_info: bluetooth.BluetoothServiceInfoBleak
    ) -> ConfigFlowResult:
        await self.async_set_unique_id(discovery_info.address)
        self._abort_if_unique_id_configured()
        self._address = discovery_info.address
        self._name = discovery_info.name or "Car Thing"
        self.context["title_placeholders"] = {"name": self._name}
        return await self.async_step_confirm()

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        configured = self._async_current_ids(include_ignore=False)
        found = {
            info.address: f"{info.name or 'Car Thing'} ({info.address})"
            for info in bluetooth.async_discovered_service_info(self.hass, connectable=True)
            if SERVICE_UUID in (u.lower() for u in info.service_uuids)
            and info.address not in configured
        }
        if user_input is not None:
            address = user_input[CONF_ADDRESS]
            await self.async_set_unique_id(address, raise_on_progress=False)
            self._abort_if_unique_id_configured()
            self._address = address
            self._name = found.get(address, "Car Thing").split(" (")[0]
            return await self.async_step_pair()
        if not found:
            return self.async_abort(reason="no_devices_found")
        return self.async_show_form(
            step_id="user", data_schema=vol.Schema({vol.Required(CONF_ADDRESS): vol.In(found)})
        )

    async def async_step_confirm(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        if user_input is not None:
            return await self.async_step_pair()
        self._set_confirm_only()
        return self.async_show_form(
            step_id="confirm", description_placeholders={"name": self._name}
        )

    # --- Pairing -----------------------------------------------------------

    async def async_step_pair(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Connect, exchange keys and show the code."""
        errors: dict[str, str] = {}
        await self._close_link()
        device = bluetooth.async_ble_device_from_address(self.hass, self._address, connectable=True)
        if device is None:
            return self.async_abort(reason="not_in_range")
        try:
            self._link = await PairingLink.open(device)
            if await self._link.status() == STATUS_PAIRED:
                await self._close_link()
                return self.async_abort(reason="already_paired")
            self._pairer = Pairer()
            await self._link.send(self._pairer.start())
            nonce_h = self._pairer.on_commit(await self._link.receive(REPLY_TIMEOUT))
            await self._link.send(nonce_h)
            self._pairer.on_nonce(await self._link.receive(REPLY_TIMEOUT))
        except (BleakError, TimeoutError, PairingError) as err:
            _LOGGER.warning("Pairing with %s failed: %s", self._address, err)
            await self._close_link()
            errors["base"] = "pairing_failed"
            return self.async_show_form(step_id="retry", errors=errors)
        return await self.async_step_code()

    async def async_step_code(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The user compares the codes; submitting confirms on our side."""
        assert self._pairer is not None
        if user_input is None:
            return self.async_show_form(
                step_id="code", description_placeholders={"code": self._pairer.code}
            )
        try:
            assert self._link is not None
            await self._link.send(self._pairer.confirm())
            self._key = self._pairer.on_confirm(await self._link.receive(CONFIRM_TIMEOUT))
        except (BleakError, TimeoutError, PairingError, AssertionError) as err:
            _LOGGER.warning("Pairing with %s failed at confirmation: %s", self._address, err)
            await self._close_link()
            return self.async_show_form(step_id="retry", errors={"base": "confirm_failed"})
        await self._close_link()
        return await self.async_step_player()

    async def async_step_retry(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Start a fresh attempt (the Car Thing shows a new code)."""
        return await self.async_step_pair()

    async def async_step_player(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        if user_input is None or not user_input.get(CONF_MEDIA_PLAYERS):
            return self.async_show_form(
                step_id="player",
                data_schema=PLAYER_SCHEMA,
                errors={"base": "no_player"} if user_input is not None else {},
            )
        assert self._key is not None
        return self.async_create_entry(
            title=self._name,
            data={CONF_ADDRESS: self._address, CONF_KEY: self._key.hex()},
            options={CONF_MEDIA_PLAYERS: user_input[CONF_MEDIA_PLAYERS]},
        )

    async def _close_link(self) -> None:
        if self._link is not None:
            await self._link.close()
            self._link = None

    @callback
    def async_remove(self) -> None:
        """The flow was closed: drop the BLE connection if still open."""
        if self._link is not None:
            link, self._link = self._link, None
            self.hass.async_create_task(link.close())

    @staticmethod
    @callback
    def async_get_options_flow(config_entry: ConfigEntry) -> OptionsFlow:
        return CarThingOptionsFlow()


class CarThingOptionsFlow(OptionsFlow):
    """Change the players the Car Thing controls."""

    async def async_step_init(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        if user_input is not None and user_input.get(CONF_MEDIA_PLAYERS):
            # Store only the new key: the single-player one is from before 0.6.
            return self.async_create_entry(data={CONF_MEDIA_PLAYERS: user_input[CONF_MEDIA_PLAYERS]})
        current = self.config_entry.options.get(CONF_MEDIA_PLAYERS) or [
            self.config_entry.options[CONF_MEDIA_PLAYER]
        ]
        return self.async_show_form(
            step_id="init",
            data_schema=self.add_suggested_values_to_schema(PLAYER_SCHEMA, {CONF_MEDIA_PLAYERS: current}),
            errors={"base": "no_player"} if user_input is not None else {},
        )
