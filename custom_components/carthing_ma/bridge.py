"""Runtime BLE link between a paired Car Thing and a media_player.

Session protocol v4, authenticated with the key agreed during pairing. It must
match firmware/app/proto.go byte for byte.

  AUTH  (write + notify)
        HA writes nonce_h (16 random bytes).
        The Car Thing picks nonce_p (8 bytes), computes
          Ks  = HMAC-SHA256(K, "carthing-ma/v2/session" || nonce_h || nonce_p)
          tag = HMAC-SHA256(Ks, "P")[:8]
        and notifies nonce_p || tag. HA checks tag and both now share Ks.
  Then both sides exchange framed messages (pairing.frame): HA writes them to
  STATE, the Car Thing notifies them on CMD. Each message is
        seq(4, big endian) || body || HMAC(Ks, dir || seq || body)[:16]
  with dir "S" for HA -> Car Thing and "C" for Car Thing -> HA. seq starts at 1
  per session in each direction and must always increase.
  HA -> Car Thing body: kind(1) || content (KIND_*).
  Car Thing -> HA body: a JSON command such as {"op": "next"}.
"""

from __future__ import annotations

import asyncio
import hashlib
import hmac
import io
import json
import logging
import os
import struct
import time
import zlib
from collections import OrderedDict
from datetime import timedelta
from typing import Any

import aiohttp
from bleak import BleakClient
from bleak.exc import BleakError
from bleak_retry_connector import BleakClientWithServiceCache, establish_connection

from homeassistant.components import bluetooth
from homeassistant.const import ATTR_ENTITY_ID
from homeassistant.core import Event, HomeAssistant, callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import entity_registry as er
from homeassistant.helpers import issue_registry as ir
from homeassistant.helpers.dispatcher import async_dispatcher_send
from homeassistant.helpers.event import (
    async_track_state_change_event,
    async_track_time_interval,
)
from homeassistant.helpers.storage import Store
from homeassistant.util import dt as dt_util

from .const import (
    AUTH_UUID,
    CMD_UUID,
    DOMAIN,
    LEGACY_FEATURES,
    LEGACY_VERSION,
    MAX_ATTRIBUTE,
    MAX_CHUNK,
    MIN_FIRMWARE_PROTOCOL,
    PROTOCOL,
    RELEASES_URL,
    STATE_UUID,
    signal_firmware,
)
from .pairing import Reassembler, frame

_LOGGER = logging.getLogger(__package__)

SESSION_LABEL = b"carthing-ma/v2/session"
AUTH_TIMEOUT = 5
RETRY_AFTER_FAILURE = 30
# HA only reports an advertisement when its data changes, so a Car Thing that
# always advertises the same thing never fires the callback again. This
# periodic poll retries on its own.
POLL_INTERVAL = timedelta(seconds=15)
# A firmware that has not said hello this long after our first message
# predates protocol 5.
HELLO_TIMEOUT = 15
# After stopping the player that holds a busy source, retry this many times,
# this many seconds apart, while its slot is released.
TAKE_OVER_ATTEMPTS = 4
TAKE_OVER_DELAY = 0.5

KIND_STATE = 0x01
KIND_LIST = 0x02
KIND_ART = 0x03
KIND_PLAYERS = 0x04  # protocol 6: every player and the next track

PAGE_SIZE = 20
ART_SIZE = 240  # pixels; BLE is slow, keep the JPEG small
ART_QUALITY = 70
PRESETS = 4
STORE_VERSION = 1
MA_DOMAIN = "music_assistant"

SIMPLE_COMMANDS = {
    "play_pause": "media_play_pause",
    "next": "media_next_track",
    "previous": "media_previous_track",
    "volume_up": "volume_up",
    "volume_down": "volume_down",
}


def _mac(key: bytes, *parts: bytes) -> bytes:
    return hmac.new(key, b"".join(parts), hashlib.sha256).digest()


def _ma_client_helper():
    """Music Assistant's public get_music_assistant_client, or None.

    It moved from actions.py to helpers.py in Home Assistant 2025.12. Without
    it the Car Thing still works through Home Assistant's services, minus
    queue shuffle, the next track's cover and taking over a busy source.
    """
    try:
        from homeassistant.components.music_assistant.helpers import get_music_assistant_client
    except ImportError:
        try:
            from homeassistant.components.music_assistant.actions import get_music_assistant_client
        except ImportError:
            return None
    return get_music_assistant_client


def _small_jpeg(data: bytes) -> bytes:
    """Resize album art for the Car Thing. Runs in the executor."""
    from PIL import Image  # Pillow ships with Home Assistant

    with Image.open(io.BytesIO(data)) as img:
        img = img.convert("RGB")
        img.thumbnail((ART_SIZE, ART_SIZE))
        out = io.BytesIO()
        img.save(out, "JPEG", quality=ART_QUALITY, optimize=True)
        return out.getvalue()


class CarThingBridge:
    """Keeps the authenticated BLE link and translates commands and state."""

    def __init__(
        self, hass: HomeAssistant, entry_id: str, address: str, key: bytes, players: list[str]
    ) -> None:
        self.hass = hass
        self.entry_id = entry_id
        self.address = address
        # Players the Car Thing can control; the user swipes between them.
        self.players: list[str] = list(players)
        self._active = 0
        self._key = key
        self._store: Store[dict[str, Any]] = Store(hass, STORE_VERSION, f"{DOMAIN}.{entry_id}")
        self._presets: list[dict | None] = [None] * PRESETS
        self._client: BleakClient | None = None
        self._session: bytes | None = None
        self._rx_seq = 0
        self._tx_seq = 0
        self._rx = Reassembler()
        self._auth_reply: asyncio.Future[bytes] | None = None
        self._retry_at: dict[str, float] = {}
        self._connect_lock = asyncio.Lock()
        self._write_lock = asyncio.Lock()
        self._last_sent: bytes | None = None
        self._unsubs: list = []
        # Playlists the Car Thing has seen, by the small id it uses for them.
        self._items: dict[int, dict] = {}
        self._ids: dict[str, int] = {}
        self._last_played: dict | None = None
        # Playlist now playing, when it was started from the Car Thing. HA and
        # Music Assistant do not expose which playlist a queue came from, so
        # anything started elsewhere shows no name.
        # Per player: the playlist it is playing, when started from here.
        self._now_playing: dict[str, dict] = {}
        self._art_source: str | None = None
        self._art_id = 0  # cover shown for the active player, 0 = none
        # Covers the Car Thing holds, oldest first, mirroring its cache.
        self._art_sent: OrderedDict[int, None] = OrderedDict()
        # The same cover reaches us by two URLs: Music Assistant's for the next
        # track, Home Assistant's once it plays. Map the second to the first.
        self._art_alias: dict[str, int] = {}
        self._next_cover: tuple[str, int] | None = None  # (title, art id)
        self._art_cache_size = 1
        self._last_overview: bytes | None = None
        self._prefetch_task: asyncio.Task | None = None
        self._prefetch_again = False
        # What the Car Thing reported in its hello (None until it does).
        self.firmware_version: str | None = None
        self.firmware_protocol: int | None = None
        self.features: frozenset[str] = LEGACY_FEATURES
        self._hello_timer: asyncio.TimerHandle | None = None

    async def async_start(self) -> None:
        stored = await self._store.async_load() or {}
        presets = stored.get("presets") or []
        self._presets = (list(presets) + [None] * PRESETS)[:PRESETS]
        if stored.get("active") in self.players:
            self._active = self.players.index(stored["active"])
        self.start()

    def start(self) -> None:
        self._unsubs.append(
            bluetooth.async_register_callback(
                self.hass,
                self._on_advertisement,
                bluetooth.BluetoothCallbackMatcher(
                    address=self.address, connectable=True
                ),
                bluetooth.BluetoothScanningMode.ACTIVE,
            )
        )
        self._unsubs.append(
            async_track_state_change_event(
                self.hass, self.players, self._on_state_change
            )
        )
        self._unsubs.append(
            async_track_time_interval(
                self.hass, self._poll, POLL_INTERVAL, name=f"{DOMAIN}_poll"
            )
        )
        _LOGGER.info("Waiting for the Car Thing %s", self.address)
        self._poll()

    async def async_stop(self, _event: Event | None = None) -> None:
        for unsub in self._unsubs:
            unsub()
        self._unsubs.clear()
        if self._hello_timer is not None:
            self._hello_timer.cancel()
        if self._client is not None:
            await self._client.disconnect()
            self._client = None

    @property
    def _ready(self) -> bool:
        return (
            self._client is not None
            and self._client.is_connected
            and self._session is not None
        )

    # --- Connection and authentication --------------------------------------

    @callback
    def _on_advertisement(
        self,
        service_info: bluetooth.BluetoothServiceInfoBleak,
        _change: bluetooth.BluetoothChange,
    ) -> None:
        self._try(service_info.address, "advertisement")

    @callback
    def _poll(self, _now=None) -> None:
        if self._ready or self._connect_lock.locked():
            return
        if bluetooth.async_address_present(self.hass, self.address, connectable=True):
            self._try(self.address, "poll")
        else:
            _LOGGER.debug("Poll: %s not seen by any connectable adapter", self.address)

    @callback
    def _try(self, address: str, origin: str) -> None:
        if self._ready or self._connect_lock.locked():
            return
        if time.monotonic() < self._retry_at.get(address, 0):
            return
        _LOGGER.debug("Trying to connect to %s (%s)", address, origin)
        self.hass.async_create_background_task(
            self._connect(address), f"{DOMAIN}_connect"
        )

    def _back_off(self, address: str) -> None:
        self._retry_at[address] = time.monotonic() + RETRY_AFTER_FAILURE

    async def _connect(self, address: str) -> None:
        async with self._connect_lock:
            if self._ready:
                return
            device = bluetooth.async_ble_device_from_address(
                self.hass, address, connectable=True
            )
            if device is None:
                _LOGGER.debug("%s is not reachable through any connectable adapter", address)
                self._back_off(address)
                return
            source = getattr(device, "details", {})
            if isinstance(source, dict):
                source = source.get("source", "?")
            try:
                client = await establish_connection(
                    BleakClientWithServiceCache,
                    device,
                    "Car Thing",
                    disconnected_callback=self._on_disconnect,
                    max_attempts=3,
                )
            except (BleakError, TimeoutError) as err:
                _LOGGER.warning("Could not connect to %s: %s", address, err)
                self._back_off(address)
                return
            try:
                if any(
                    client.services.get_characteristic(uuid) is None
                    for uuid in (CMD_UUID, STATE_UUID, AUTH_UUID)
                ):
                    self._log_services(client, address, source)
                    # It may be a stale cached service table: clear it so the
                    # next attempt discovers it again.
                    await client.clear_cache()
                    await client.disconnect()
                    return
                self._session = None
                self._client = client
                await client.start_notify(AUTH_UUID, self._on_auth)
                await client.start_notify(CMD_UUID, self._on_command)
                session = await self._authenticate(client)
            except (BleakError, TimeoutError) as err:
                self._client = None
                if isinstance(err, BleakError):
                    # A GATT error here (such as "Write not permitted") usually
                    # means the cached handles are stale: BlueZ on the Car Thing
                    # can number the service differently after a reboot or a
                    # daemon restart. Rediscover on the next attempt.
                    _LOGGER.warning(
                        "Failed setting up %s: %s. Clearing the cached services and retrying",
                        address,
                        err,
                    )
                    try:
                        await client.clear_cache()
                    except BleakError:
                        pass
                    await client.disconnect()
                    return
                _LOGGER.warning("Failed setting up %s: %s", address, err)
                await client.disconnect()
                self._back_off(address)
                return
            if session is None:
                _LOGGER.warning(
                    "%s (via %s) failed authentication: either it is not your Car "
                    "Thing or it was unpaired. Retrying in %d s",
                    address,
                    source,
                    RETRY_AFTER_FAILURE,
                )
                self._client = None
                await client.disconnect()
                self._back_off(address)
                return
            self._session = session
            self._rx_seq = 0
            self._tx_seq = 0
            self._rx = Reassembler()
            self._last_sent = None
            # A new session means a restarted Car Thing may have lost the art.
            self._art_source = None
            self._art_id = 0
            self._art_sent.clear()
            self._art_alias.clear()
            self._next_cover = None
            self._last_overview = None
            self._retry_at.pop(address, None)
            # The Car Thing may have been reflashed: wait for its hello again.
            # The version stays as it was until then, so the UI does not blink.
            self.firmware_protocol = None
            if self._hello_timer is not None:
                self._hello_timer.cancel()
            self._hello_timer = self.hass.loop.call_later(HELLO_TIMEOUT, self._no_hello)
            _LOGGER.info(
                "Connected and authenticated with the Car Thing %s via %s (MTU %s)",
                address,
                source,
                client.mtu_size,
            )
        await self._refresh()

    async def _authenticate(self, client: BleakClient) -> bytes | None:
        nonce_h = os.urandom(16)
        self._auth_reply = self.hass.loop.create_future()
        try:
            await client.write_gatt_char(AUTH_UUID, nonce_h, response=True)
            reply = await asyncio.wait_for(self._auth_reply, AUTH_TIMEOUT)
        finally:
            self._auth_reply = None
        if len(reply) != 16:
            return None
        nonce_p, tag = reply[:8], reply[8:]
        session = _mac(self._key, SESSION_LABEL, nonce_h, nonce_p)
        if not hmac.compare_digest(_mac(session, b"P")[:8], tag):
            return None
        return session

    @callback
    def _on_auth(self, _sender, data: bytearray) -> None:
        if self._auth_reply is not None and not self._auth_reply.done():
            self._auth_reply.set_result(bytes(data))

    @staticmethod
    def _log_services(client: BleakClient, address: str, source: str) -> None:
        lines = []
        for service in client.services:
            chars = ", ".join(
                f"{c.uuid}[{'/'.join(c.properties)}]" for c in service.characteristics
            )
            lines.append(f"  {service.uuid}: {chars or '(no characteristics)'}")
        _LOGGER.warning(
            "%s (via %s) does not expose all characteristics. Services seen:\n%s",
            address,
            source,
            "\n".join(lines) or "  (none)",
        )

    @callback
    def _on_disconnect(self, client: BleakClient) -> None:
        # bleak-retry-connector also calls this on every failed attempt, and an
        # old client can report late: only the current session's client counts.
        if client is not self._client:
            return
        if self._session is not None:
            _LOGGER.info("Car Thing disconnected; will retry on the next poll")
        self._client = None
        self._session = None

    # --- Commands Car Thing -> HA -------------------------------------------

    def _open(self, chunk: bytes) -> bytes | None:
        """Verify one framed message from the Car Thing; None until complete."""
        msg = self._rx.add(chunk)
        session = self._session
        if msg is None or session is None:
            return None
        if len(msg) < 4 + 1 + 16:
            _LOGGER.debug("Command dropped (size %d)", len(msg))
            return None
        seq_raw, body, tag = msg[:4], msg[4:-16], msg[-16:]
        if not hmac.compare_digest(_mac(session, b"C", seq_raw, body)[:16], tag):
            _LOGGER.warning("Command with bad signature dropped")
            return None
        (seq,) = struct.unpack(">I", seq_raw)
        if seq <= self._rx_seq:
            _LOGGER.warning("Replayed command dropped (seq %d)", seq)
            return None
        self._rx_seq = seq
        return body

    @callback
    def _on_command(self, _sender, data: bytearray) -> None:
        body = self._open(bytes(data))
        if body is None:
            return
        try:
            cmd = json.loads(body)
            op = cmd["op"]
        except (ValueError, KeyError, TypeError):
            _LOGGER.warning("Unreadable command: %r", body)
            return
        # Volume and transport go to debug: the knob sends many of them.
        level = logging.DEBUG if op in SIMPLE_COMMANDS or op == "volume_set" else logging.INFO
        _LOGGER.log(level, "Command from the Car Thing: %s", cmd)
        self.hass.async_create_background_task(self._run(op, cmd), f"{DOMAIN}_command")

    async def _run(self, op: str, cmd: dict) -> None:
        try:
            if op == "play_pause" and not self._is_playing(self.entity_id):
                # Resuming can hit a busy Spotify account like a new playlist.
                await self._start(lambda: self._player_call("media_play", blocking=True), "resume")
            elif op in SIMPLE_COMMANDS:
                await self._player_call(SIMPLE_COMMANDS[op])
            elif op == "shuffle":
                await self._toggle_shuffle()
            elif op == "volume_set":
                await self._player_call("volume_set", volume_level=min(int(cmd["v"]), 100) / 100)
            elif op == "list":
                await self._send_list(int(cmd.get("offset", 0)))
            elif op == "play":
                await self._play(self._items.get(int(cmd["id"])), f"list item {cmd['id']}")
            elif op == "preset_play":
                await self._play(self._preset(cmd), f"preset {cmd['n']}")
            elif op == "preset_save":
                await self._save_preset(cmd)
            elif op == "player":
                await self._switch_player(int(cmd.get("dir", 1)))
            elif op == "hello":
                self._on_hello(cmd)
            else:
                _LOGGER.warning("Unknown command: %s", op)
        except Exception:  # noqa: BLE001 - one bad command must not kill the link
            _LOGGER.exception("Command %s failed", op)

    async def _player_call(self, service: str, blocking: bool = False, **data: Any) -> None:
        await self.hass.services.async_call(
            "media_player", service, {ATTR_ENTITY_ID: self.entity_id, **data}, blocking=blocking
        )

    # --- Firmware version -----------------------------------------------------

    @callback
    def _on_hello(self, cmd: dict) -> None:
        if self._hello_timer is not None:
            self._hello_timer.cancel()
            self._hello_timer = None
        version = str(cmd.get("fw") or "unknown")
        self._art_cache_size = max(1, int(cmd.get("art_cache") or 1))
        self._set_firmware(
            version[1:] if version.startswith("v") else version,
            int(cmd.get("proto") or 0),
            frozenset(cmd.get("features") or ()),
        )
        self._schedule_prefetch()

    @callback
    def _no_hello(self) -> None:
        self._hello_timer = None
        if self._ready and self.firmware_protocol is None:
            _LOGGER.info("The Car Thing sent no hello: firmware older than protocol 5")
            self._set_firmware(LEGACY_VERSION, 4, LEGACY_FEATURES)

    @callback
    def _set_firmware(self, version: str, protocol: int, features: frozenset[str]) -> None:
        self.firmware_version, self.firmware_protocol, self.features = version, protocol, features
        _LOGGER.info("Car Thing firmware %s, protocol %d, features %s", version, protocol, sorted(features))
        issue_id = f"firmware_outdated_{self.entry_id}"
        if protocol < MIN_FIRMWARE_PROTOCOL:
            ir.async_create_issue(
                self.hass,
                DOMAIN,
                issue_id,
                is_fixable=False,
                is_persistent=False,
                severity=ir.IssueSeverity.ERROR,
                translation_key="firmware_outdated",
                translation_placeholders={"installed": version, "url": RELEASES_URL},
                learn_more_url=RELEASES_URL,
            )
        else:
            ir.async_delete_issue(self.hass, DOMAIN, issue_id)
        async_dispatcher_send(self.hass, signal_firmware(self.entry_id))

    # --- Players --------------------------------------------------------------

    @property
    def entity_id(self) -> str:
        """The player the Car Thing controls right now."""
        return self.players[self._active]

    def _player_name(self) -> str:
        state = self.hass.states.get(self.entity_id)
        return (state.attributes.get("friendly_name") if state else None) or self.entity_id

    async def _switch_player(self, direction: int) -> None:
        if len(self.players) < 2:
            return
        self._active = (self._active + (1 if direction > 0 else -1)) % len(self.players)
        _LOGGER.info("Car Thing now controls %s", self.entity_id)
        # The art belongs to the previous player; the new one's is often in the
        # Car Thing's cache already. Playlists come from the Music Assistant
        # library, so the ids the Car Thing has stay valid.
        self._art_source = None
        self._art_id = 0
        await self._save_store()
        await self._refresh()

    def _is_playing(self, entity_id: str) -> bool:
        state = self.hass.states.get(entity_id)
        return bool(state and state.state == "playing")

    @staticmethod
    def _held_by(err: BaseException) -> tuple[str | None, str | None] | None:
        """(queue_id, player name) when err says another player holds the source.

        Music Assistant refuses to start when a Spotify account (or any single
        stream source) is busy on another of its players, with a
        ProviderStreamHeldError naming that player; its own UI then offers to
        stop it. HA's Music Assistant integration re-raises it as a
        HomeAssistantError with the original as the cause.
        """
        cause: BaseException | None = err
        while cause is not None:
            if type(cause).__name__ == "ProviderStreamHeldError" or getattr(cause, "error_code", None) == 29:
                data = getattr(cause, "data", None) or {}
                name = data.get("player_name")
                if name is None:
                    # "Spotify is already playing on Despacho. Stop playback there first."
                    message = str(cause)
                    if " is already playing on " in message:
                        name = message.split(" is already playing on ", 1)[1].split(". ", 1)[0].rstrip(".")
                return data.get("queue_id"), name
            cause = cause.__cause__
        return None

    def _ma_client(self) -> Any:
        """The Music Assistant client behind our player, if it is one.

        Through Music Assistant's public helper, never its entity objects.
        """
        entry_id = self._ma_entry_id()
        if entry_id is None:
            return None
        get_client = _ma_client_helper()
        if get_client is None:
            return None
        try:
            return get_client(self.hass, entry_id)
        except HomeAssistantError:
            return None  # Music Assistant is not loaded (yet)

    def _ma_player_id(self) -> str | None:
        """Music Assistant player id of our player: its entity's unique id."""
        entity = er.async_get(self.hass).async_get(self.entity_id)
        return entity.unique_id if entity is not None else None

    async def _stop_holder(self, queue_id: str | None, name: str | None) -> bool:
        """Stop the Music Assistant player that holds the source. True if stopped."""
        mass = self._ma_client()
        if mass is None:
            return False
        if queue_id is None and name:
            for player in getattr(mass.players, "players", None) or []:
                if getattr(player, "display_name", None) == name or getattr(player, "name", None) == name:
                    queue_id = player.player_id
                    break
        if queue_id is None:
            return False
        # The client renamed queue_command_stop to stop; HA may ship either.
        stop = getattr(mass.player_queues, "queue_command_stop", None) or mass.player_queues.stop
        await stop(queue_id)
        return True

    async def _start(self, action, what: str) -> None:
        """Start playback, taking over a busy source only when Music Assistant asks.

        Nothing is stopped up front: another source, or a second Spotify account
        that steps in for a busy one, may play fine. Only when Music Assistant
        refuses because another of its players holds the source (the question
        its UI would ask) is that player stopped and the start tried again.
        Stop rather than pause: Music Assistant stops a paused holder the same
        way, and keeps its queue to resume later.
        """
        for attempt in range(TAKE_OVER_ATTEMPTS + 1):
            try:
                await action()
                return
            except Exception as err:  # noqa: BLE001 - re-raised unless it is the busy source
                held = self._held_by(err)
                if held is None or attempt == TAKE_OVER_ATTEMPTS:
                    raise
                if attempt == 0:
                    _LOGGER.info("%s: %s. Taking over", what, err)
                    if not await self._stop_holder(*held):
                        raise
                # The holder frees its slot shortly after stopping.
                await asyncio.sleep(TAKE_OVER_DELAY)

    async def _save_store(self) -> None:
        await self._store.async_save({"presets": self._presets, "active": self.entity_id})

    # --- Library and presets --------------------------------------------------

    def _ma_entry_id(self) -> str | None:
        """Music Assistant config entry that owns our player, if any."""
        entity = er.async_get(self.hass).async_get(self.entity_id)
        if entity is None or entity.config_entry_id is None:
            return None
        entry = self.hass.config_entries.async_get_entry(entity.config_entry_id)
        if entry is None or entry.domain != MA_DOMAIN:
            return None
        return entry.entry_id

    def _item_id(self, item: dict) -> int:
        uri = item["uri"]
        if uri not in self._ids:
            self._ids[uri] = len(self._ids) + 1
        item_id = self._ids[uri]
        self._items[item_id] = item
        return item_id

    async def _send_list(self, offset: int) -> None:
        entry_id = self._ma_entry_id()
        items: list[dict] = []
        more = False
        if entry_id is not None:
            response = await self.hass.services.async_call(
                MA_DOMAIN,
                "get_library",
                {
                    "config_entry_id": entry_id,
                    "media_type": "playlist",
                    "limit": PAGE_SIZE + 1,
                    "offset": offset,
                    "order_by": "name",
                },
                blocking=True,
                return_response=True,
            )
            found = (response or {}).get("items") or []
            more = len(found) > PAGE_SIZE
            items = [
                {"uri": i["uri"], "media_type": i.get("media_type", "playlist"), "name": i["name"]}
                for i in found[:PAGE_SIZE]
                if i.get("uri") and i.get("name")
            ]
        payload = {
            "kind": "playlist",
            "offset": offset,
            "more": more,
            "items": [{"id": self._item_id(i), "n": i["name"]} for i in items],
        }
        await self._send(KIND_LIST, json.dumps(payload, ensure_ascii=False).encode())

    async def _play(self, item: dict | None, what: str) -> None:
        if item is None:
            _LOGGER.warning("Nothing to play for %s", what)
            return
        _LOGGER.info("Playing %s (%s) on %s", item["name"], item["uri"], self.entity_id)

        async def play() -> None:
            # Blocking, so a failure raises and _start can react to it.
            if self._ma_entry_id() is not None:
                await self.hass.services.async_call(
                    MA_DOMAIN,
                    "play_media",
                    {ATTR_ENTITY_ID: self.entity_id, "media_id": item["uri"], "media_type": item["media_type"]},
                    blocking=True,
                )
            else:
                await self._player_call(
                    "play_media",
                    blocking=True,
                    media_content_id=item["uri"],
                    media_content_type=item["media_type"],
                )

        await self._start(play, item["name"])
        self._last_played = item
        self._now_playing[self.entity_id] = item
        await self._send_state()

    def _preset(self, cmd: dict) -> dict | None:
        n = int(cmd["n"])
        return self._presets[n - 1] if 1 <= n <= PRESETS else None

    async def _save_preset(self, cmd: dict) -> None:
        n = int(cmd["n"])
        if not 1 <= n <= PRESETS:
            return
        item = self._items.get(int(cmd["id"])) if "id" in cmd else self._last_played
        if item is None:
            _LOGGER.debug("Preset %d not saved: nothing to save", n)
            return
        self._presets[n - 1] = dict(item)
        await self._save_store()
        _LOGGER.info("Preset %d = %s", n, item["name"])
        await self._send_state()

    # --- State HA -> Car Thing ----------------------------------------------

    @callback
    def _on_state_change(self, event: Event) -> None:
        entity_id = event.data.get("entity_id")
        new = event.data.get("new_state")
        if new is None or new.state in ("idle", "off", "standby", "unavailable", "unknown"):
            # The queue ended or the player stopped: the playlist is over.
            self._now_playing.pop(entity_id, None)
        if not self._ready:
            return
        if entity_id == self.entity_id:
            self.hass.async_create_background_task(self._refresh(), f"{DOMAIN}_refresh")
        else:
            # Another player: only the overview and its prefetched cover.
            self._schedule_prefetch()

    async def _refresh(self) -> None:
        """Active player first: state, its cover, then everything prefetched."""
        self._pick_art()
        await self._send_state()
        await self._send_art()
        self._schedule_prefetch()

    @staticmethod
    def _can_shuffle(state) -> bool:
        # MediaPlayerEntityFeature.SHUFFLE_SET
        return bool(state and (state.attributes.get("supported_features") or 0) & 32768)

    def _ma_queue(self) -> tuple[Any, Any] | None:
        """Music Assistant client and queue behind our player, if it is one.

        HA's media_player.shuffle_set on a Music Assistant player does nothing
        when the player has no active queue, while Music Assistant's own UI
        shuffles the player's queue. Going to the queue directly does the same.
        """
        mass = self._ma_client()
        player_id = self._ma_player_id() if mass is not None else None
        if player_id is None:
            return None
        # The queue the player is playing from (it may be another player's),
        # else its own: what Music Assistant's media player calls active_queue.
        player = mass.players.get(player_id)
        source = getattr(player, "active_source", None)
        queue = (mass.player_queues.get(source) if source else None) or mass.player_queues.get(player_id)
        return (mass, queue) if queue is not None else None

    async def _toggle_shuffle(self) -> None:
        ma = self._ma_queue()
        if ma is not None:
            mass, queue = ma
            enable = not queue.shuffle_enabled
            _LOGGER.debug("Shuffle %s on Music Assistant queue %s", enable, queue.queue_id)
            # The client renamed queue_command_shuffle to shuffle; HA may ship either.
            shuffle = getattr(mass.player_queues, "queue_command_shuffle", None) or mass.player_queues.shuffle
            await shuffle(queue.queue_id, enable)
        else:
            state = self.hass.states.get(self.entity_id)
            current = bool(state and state.attributes.get("shuffle"))
            await self._player_call("shuffle_set", blocking=True, shuffle=not current)
        await self._send_state()

    def _shuffle_state(self, state) -> bool | None:
        """Current shuffle, or None when the player cannot shuffle."""
        ma = self._ma_queue()
        if ma is not None:
            return bool(ma[1].shuffle_enabled)
        if not self._can_shuffle(state):
            return None
        return state.attributes.get("shuffle")

    def _state_payload(self) -> dict:
        state = self.hass.states.get(self.entity_id)
        attrs = state.attributes if state else {}
        return {
            "s": state.state if state else "unavailable",
            "t": attrs.get("media_title") or "",
            "a": attrs.get("media_artist") or "",
            "al": attrs.get("media_album_name") or "",
            "pl": (self._now_playing.get(self.entity_id) or {}).get("name", ""),
            "pn": self._player_name(),
            "pi": self._active,
            "pc": len(self.players),
            # None (not sent to the UI) when the player cannot shuffle.
            "sh": self._shuffle_state(state),
            "v": round(attrs.get("volume_level") or 0, 2),
            "art": self._art_id,
            "p": [p["name"] if p else None for p in self._presets],
            "tz": int(dt_util.now().utcoffset().total_seconds()),
            "lib": self._ma_entry_id() is not None,
            "proto": PROTOCOL,
            "need": MIN_FIRMWARE_PROTOCOL,
        }

    async def _send_state(self) -> None:
        payload = self._state_payload()
        data = json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode()
        # Position updates fire events without changing what we send.
        if data == self._last_sent:
            return
        # The clock goes in every message but does not count as a change.
        payload["now"] = int(time.time())
        sent = json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode()
        if await self._send(KIND_STATE, sent):
            self._last_sent = data

    # --- Album covers, cache and prefetch --------------------------------------

    def _art_id_for(self, source: str) -> int:
        """Stable id for a cover, so the Car Thing never gets it twice."""
        return self._art_alias.get(source) or zlib.crc32(source.encode()) or 1

    @property
    def _prefetching(self) -> bool:
        return "prefetch" in self.features and self._art_cache_size > 1

    async def _ensure_art(self, source: str, fetch) -> int:
        """Send a cover unless the Car Thing has it. Returns its id, 0 on failure."""
        art_id = self._art_id_for(source)
        if art_id in self._art_sent:
            self._art_sent.move_to_end(art_id)
            return art_id
        raw = await fetch()
        if not raw:
            return 0
        try:
            jpeg = await self.hass.async_add_executor_job(_small_jpeg, raw)
        except Exception:  # noqa: BLE001 - a broken image is just no cover
            _LOGGER.debug("Could not resize a cover", exc_info=True)
            return 0
        if not await self._send(KIND_ART, struct.pack(">I", art_id) + jpeg):
            return 0
        self._art_sent[art_id] = None
        while len(self._art_sent) > self._art_cache_size:
            self._art_sent.popitem(last=False)
        return art_id

    def _entity_fetcher(self, entity_id: str):
        async def fetch() -> bytes | None:
            from homeassistant.components.media_player.const import DATA_COMPONENT

            component = self.hass.data.get(DATA_COMPONENT)
            entity = component.get_entity(entity_id) if component else None
            if entity is None:
                return None
            try:
                data, _content_type = await entity.async_get_media_image()
                return data
            except Exception:  # noqa: BLE001 - art is optional
                _LOGGER.debug("Could not get the cover of %s", entity_id, exc_info=True)
                return None

        return fetch

    def _url_fetcher(self, url: str):
        async def fetch() -> bytes | None:
            from homeassistant.helpers.aiohttp_client import async_get_clientsession

            try:
                async with async_get_clientsession(self.hass).get(url, timeout=aiohttp.ClientTimeout(total=15)) as resp:
                    resp.raise_for_status()
                    return await resp.read()
            except Exception:  # noqa: BLE001 - art is optional
                _LOGGER.debug("Could not download %s", url, exc_info=True)
                return None

        return fetch

    def _cached_art(self, source: str, title: str) -> int:
        """Id of this cover if the Car Thing has it, else 0."""
        art_id = self._art_id_for(source)
        if art_id in self._art_sent:
            return art_id
        if self._next_cover and self._next_cover[0] == title and self._next_cover[1] in self._art_sent:
            # The track we prefetched as "next" is now playing: same cover.
            self._art_alias[source] = self._next_cover[1]
            while len(self._art_alias) > 4 * self._art_cache_size:
                self._art_alias.pop(next(iter(self._art_alias)))
            return self._next_cover[1]
        return 0

    @callback
    def _pick_art(self) -> None:
        """Before a state goes out: the new cover if cached, else none.

        So the first state after a skip or a swipe already shows the right
        cover, or at least never the previous track's.
        """
        if "art" not in self.features:
            return
        state = self.hass.states.get(self.entity_id)
        source = state.attributes.get("entity_picture") if state else None
        if source == self._art_source:
            return
        art_id = self._cached_art(source, state.attributes.get("media_title") or "") if source else 0
        if art_id or not source:
            self._art_source = source
        self._art_id = art_id

    async def _send_art(self) -> None:
        """Cover of the active player, when _pick_art did not find it cached."""
        if "art" not in self.features:
            return
        state = self.hass.states.get(self.entity_id)
        source = state.attributes.get("entity_picture") if state else None
        if source == self._art_source:
            return
        self._art_source = source
        if not source:
            self._art_id = 0
            await self._send_state()
            return
        art_id = self._cached_art(source, state.attributes.get("media_title") or "")
        if not art_id:
            # Hide the previous album's cover while the new one travels.
            self._art_id = 0
            await self._send_state()
            art_id = await self._ensure_art(source, self._entity_fetcher(self.entity_id))
        if self._art_source != source:
            return  # the track changed meanwhile
        self._art_id = art_id if art_id in self._art_sent else 0
        await self._send_state()

    def _next_track(self) -> tuple[dict, str | None] | None:
        """Next track of the active player and the URL of its cover."""
        mass = self._ma_client()
        ma = self._ma_queue()
        if mass is None or ma is None:
            return None
        item = getattr(ma[1], "next_item", None)
        if item is None:
            return None
        media = getattr(item, "media_item", None)
        title = getattr(media, "name", None) or getattr(item, "name", "")
        artists = ", ".join(a.name for a in (getattr(media, "artists", None) or []) if getattr(a, "name", None))
        try:
            url = mass.get_media_item_image_url(item)
        except Exception:  # noqa: BLE001 - no cover is fine
            url = None
        return {"t": title, "a": artists}, url

    def _overview(self, next_track: dict | None) -> dict:
        players = []
        for entity_id in self.players:
            state = self.hass.states.get(entity_id)
            attrs = state.attributes if state else {}
            source = attrs.get("entity_picture")
            art_id = self._art_id_for(source) if source else 0
            players.append({
                "n": attrs.get("friendly_name") or entity_id,
                "s": state.state if state else "unavailable",
                "t": attrs.get("media_title") or "",
                "a": attrs.get("media_artist") or "",
                # Only a cover the Car Thing has; it shows none otherwise.
                "art": art_id if art_id in self._art_sent else 0,
            })
        return {"players": players, "next": next_track}

    async def _send_overview(self, next_track: dict | None) -> None:
        data = json.dumps(self._overview(next_track), ensure_ascii=False, separators=(",", ":")).encode()
        if data != self._last_overview and await self._send(KIND_PLAYERS, data):
            self._last_overview = data

    @callback
    def _schedule_prefetch(self) -> None:
        if not self._ready or not self._prefetching:
            return
        if self._prefetch_task is not None and not self._prefetch_task.done():
            self._prefetch_again = True
            return
        self._prefetch_task = self.hass.async_create_background_task(self._prefetch(), f"{DOMAIN}_prefetch")

    async def _prefetch(self) -> None:
        """Covers likely needed next, most likely first, then the overview.

        1. The next track of the active player (skipping shows it at once).
        2. What the other players are playing (swiping shows it at once).
        Each cover is one message, so a state update never waits behind more
        than one of them. The active player's own cover is not here: _refresh
        sends it before scheduling this.
        """
        while True:
            self._prefetch_again = False
            next_track: dict | None = None
            nxt = self._next_track()
            if nxt is not None:
                next_track, url = nxt
                if url:
                    art_id = await self._ensure_art(url, self._url_fetcher(url))
                    next_track["art"] = art_id
                    if art_id:
                        self._next_cover = (next_track["t"], art_id)
            await self._send_overview(next_track)
            for entity_id in self.players:
                if entity_id == self.entity_id or not self._ready:
                    continue
                state = self.hass.states.get(entity_id)
                source = state.attributes.get("entity_picture") if state else None
                if source:
                    await self._ensure_art(source, self._entity_fetcher(entity_id))
            await self._send_overview(next_track)
            if not self._prefetch_again or not self._ready:
                return

    async def _send(self, kind: int, content: bytes) -> bool:
        """Seal, frame and write one message to the Car Thing."""
        async with self._write_lock:
            client, session = self._client, self._session
            if client is None or session is None or not client.is_connected:
                return False
            self._tx_seq += 1
            seq = struct.pack(">I", self._tx_seq)
            body = bytes([kind]) + content
            message = seq + body + _mac(session, b"S", seq, body)[:16]
            # One write carries at most MTU - 3 bytes, and an attribute value
            # can never exceed 512 bytes (BlueZ answers "Invalid attribute
            # length"), even when the MTU is 517.
            size = min(MAX_ATTRIBUTE, max(MAX_CHUNK, (client.mtu_size or 23) - 3))
            try:
                for chunk in frame(message, size):
                    await client.write_gatt_char(STATE_UUID, chunk, response=True)
            except (BleakError, TimeoutError) as err:
                _LOGGER.warning("Failed sending to the Car Thing: %s", err)
                return False
            return True
