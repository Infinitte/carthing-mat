#!/usr/bin/env python3
"""Protocol versions of the firmware and the integration, and their docs.

    scripts/protocol.py check   fail if the code and docs/PROTOCOL.md disagree
    scripts/protocol.py notes   compatibility section for the release notes
"""
from __future__ import annotations

import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PROTO_GO = ROOT / "firmware/app/proto.go"
CONST_PY = ROOT / "custom_components/carthing_ma/const.py"
DOC = ROOT / "docs/PROTOCOL.md"
RULE = re.compile(
    r"The current integration speaks protocol (\d+) and works with firmware of\s+protocol (\d+) or newer\."
)


def _int(path: Path, pattern: str) -> int:
    match = re.search(pattern, path.read_text(), re.M)
    if not match:
        sys.exit(f"{path.relative_to(ROOT)}: no match for {pattern!r}")
    return int(match.group(1))


def versions() -> tuple[int, int, int]:
    """Firmware protocol, integration protocol, oldest firmware protocol accepted."""
    return (
        _int(PROTO_GO, r"^const Protocol = (\d+)"),
        _int(CONST_PY, r"^PROTOCOL = (\d+)"),
        _int(CONST_PY, r"^MIN_FIRMWARE_PROTOCOL = (\d+)"),
    )


def table() -> dict[int, tuple[str, str, str]]:
    """Protocol -> (adds, first firmware, first integration) from the docs."""
    rows = {}
    for line in DOC.read_text().splitlines():
        cells = [c.strip() for c in line.strip().strip("|").split("|")]
        if len(cells) == 4 and cells[0].isdigit():
            rows[int(cells[0])] = (cells[1], cells[2], cells[3])
    return rows


def check() -> int:
    firmware, integration, minimum = versions()
    rows = table()
    errors = []
    for name, value in (("firmware Protocol", firmware), ("integration PROTOCOL", integration),
                        ("MIN_FIRMWARE_PROTOCOL", minimum)):
        if value not in rows:
            errors.append(f"{name} is {value} but docs/PROTOCOL.md has no row for it")
    if rows and sorted(rows) != list(range(min(rows), max(rows) + 1)):
        errors.append(f"docs/PROTOCOL.md skips a protocol: {sorted(rows)}")
    if rows and max(rows) != max(firmware, integration):
        errors.append(f"docs/PROTOCOL.md goes up to {max(rows)}, the code to {max(firmware, integration)}")
    if minimum > integration:
        errors.append(f"MIN_FIRMWARE_PROTOCOL {minimum} is above PROTOCOL {integration}")
    rule = RULE.search(DOC.read_text())
    if not rule:
        errors.append("docs/PROTOCOL.md lost the sentence 'The current integration speaks protocol N ...'")
    elif (int(rule.group(1)), int(rule.group(2))) != (integration, minimum):
        errors.append(
            f"docs/PROTOCOL.md says protocol {rule.group(1)}, firmware {rule.group(2)} or newer; "
            f"const.py has PROTOCOL {integration}, MIN_FIRMWARE_PROTOCOL {minimum}"
        )
    for error in errors:
        print(f"error: {error}", file=sys.stderr)
    if not errors:
        print(f"ok: firmware protocol {firmware}, integration protocol {integration}, "
              f"needs firmware protocol {minimum}+")
    return 1 if errors else 0


def notes() -> int:
    firmware, integration, minimum = versions()
    first = table().get(minimum, ("", "?", "?"))[1]
    print("## Compatibility")
    print()
    print(f"- Firmware: protocol {firmware}.")
    print(f"- Integration: protocol {integration}. Works with firmware of protocol {minimum} "
          f"or newer (firmware {first} or later).")
    print()
    print("The firmware and the integration do not need to come from the same release. "
          "See [docs/PROTOCOL.md](https://github.com/Infinitte/carthing-mat/blob/main/docs/PROTOCOL.md).")
    print()
    return 0


if __name__ == "__main__":
    command = sys.argv[1] if len(sys.argv) > 1 else "check"
    sys.exit({"check": check, "notes": notes}.get(command, lambda: sys.exit(__doc__))())
