"""Pairing (protocol v3), Home Assistant side.

Numeric comparison in the style of Bluetooth LE Secure Connections: X25519
plus a commitment from the Car Thing, so an attacker in the middle gets a
single guess (1 in 1,000,000) per attempt. It must match
firmware/app/pair.go byte for byte.

    HA -> CT  0x01 START      pk_h(32)
    CT -> HA  0x02 COMMIT     pk_c(32) || C(16)
    HA -> CT  0x03 NONCE_H    n_h(16)
    CT -> HA  0x04 NONCE_C    n_c(16)           HA checks C
    both      T = pk_h || pk_c || n_h || n_c, code, key
    HA -> CT  0x05 CONFIRM_H  HMAC(key, "carthing-ma/v3/confirm-ha" || T)[:16]
    CT -> HA  0x06 CONFIRM_C  HMAC(key, "carthing-ma/v3/confirm-ct" || T)[:16]
    CT -> HA  0x7f ERROR      reason(1)
"""

from __future__ import annotations

import hashlib
import hmac
import os

from cryptography.hazmat.primitives.asymmetric.x25519 import (
    X25519PrivateKey,
    X25519PublicKey,
)
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat

MSG_START = 0x01
MSG_COMMIT = 0x02
MSG_NONCE_H = 0x03
MSG_NONCE_C = 0x04
MSG_CONFIRM_H = 0x05
MSG_CONFIRM_C = 0x06
MSG_ERROR = 0x7F

ERRORS = {0x01: "already paired", 0x02: "protocol error", 0x03: "confirmation rejected"}

STATUS_PAIRED = 0x00
STATUS_PAIRABLE = 0x01

LABEL_COMMIT = b"carthing-ma/v3/commit"
LABEL_CODE = b"carthing-ma/v3/code"
LABEL_KEY = b"carthing-ma/v3/key"
LABEL_CONFIRM_HA = b"carthing-ma/v3/confirm-ha"
LABEL_CONFIRM_CT = b"carthing-ma/v3/confirm-ct"


class PairingError(Exception):
    """The pairing attempt failed and has to start over."""


def _sha(*parts: bytes) -> bytes:
    return hashlib.sha256(b"".join(parts)).digest()


def _mac(key: bytes, *parts: bytes) -> bytes:
    return hmac.new(key, b"".join(parts), hashlib.sha256).digest()


def frame(msg: bytes, size: int) -> list[bytes]:
    """Split a message into chunks of at most size bytes, header included."""
    step = size - 1
    chunks = []
    for i in range(0, len(msg), step):
        end = min(i + step, len(msg))
        chunks.append((b"\x00" if end == len(msg) else b"\x01") + msg[i:end])
    return chunks


class Reassembler:
    """Join framed chunks back into messages."""

    def __init__(self) -> None:
        self._buf = bytearray()

    def add(self, chunk: bytes) -> bytes | None:
        if not chunk:
            return None
        self._buf.extend(chunk[1:])
        if chunk[0] != 0x00:
            return None
        msg = bytes(self._buf)
        self._buf.clear()
        return msg


def _check(msg: bytes, kind: int, length: int) -> bytes:
    if msg and msg[0] == MSG_ERROR:
        reason = ERRORS.get(msg[1] if len(msg) > 1 else 0, "unknown error")
        raise PairingError(f"the Car Thing refused: {reason}")
    if not msg or msg[0] != kind or len(msg) != 1 + length:
        raise PairingError(f"unexpected message (wanted 0x{kind:02x})")
    return msg[1:]


class Pairer:
    """One pairing attempt. Feed it the Car Thing's messages in order."""

    def __init__(self, private_scalar: bytes | None = None, nonce: bytes | None = None) -> None:
        # Fixed values are only for tests.
        self._priv = (
            X25519PrivateKey.from_private_bytes(private_scalar)
            if private_scalar
            else X25519PrivateKey.generate()
        )
        self._pk_h = self._priv.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)
        self._n_h = nonce or os.urandom(16)
        self._pk_c = self._commit = None
        self.code: str | None = None
        self.key: bytes | None = None
        self._transcript = b""

    def start(self) -> bytes:
        return bytes([MSG_START]) + self._pk_h

    def on_commit(self, msg: bytes) -> bytes:
        body = _check(msg, MSG_COMMIT, 48)
        self._pk_c, self._commit = body[:32], body[32:]
        return bytes([MSG_NONCE_H]) + self._n_h

    def on_nonce(self, msg: bytes) -> str:
        n_c = _check(msg, MSG_NONCE_C, 16)
        if not hmac.compare_digest(_sha(LABEL_COMMIT, self._pk_c, self._pk_h, n_c)[:16], self._commit):
            raise PairingError("the Car Thing's commitment does not match")
        try:
            shared = self._priv.exchange(X25519PublicKey.from_public_bytes(self._pk_c))
        except ValueError as err:  # low-order point
            raise PairingError("invalid Car Thing public key") from err
        self._transcript = self._pk_h + self._pk_c + self._n_h + n_c
        self.key = _mac(shared, LABEL_KEY, self._transcript)
        value = int.from_bytes(_sha(LABEL_CODE, self._transcript)[:4], "big") % 1_000_000
        self.code = f"{value:06d}"
        return self.code

    def confirm(self) -> bytes:
        assert self.key is not None
        return bytes([MSG_CONFIRM_H]) + _mac(self.key, LABEL_CONFIRM_HA, self._transcript)[:16]

    def on_confirm(self, msg: bytes) -> bytes:
        tag = _check(msg, MSG_CONFIRM_C, 16)
        assert self.key is not None
        if not hmac.compare_digest(_mac(self.key, LABEL_CONFIRM_CT, self._transcript)[:16], tag):
            raise PairingError("the Car Thing's confirmation does not match")
        return self.key
