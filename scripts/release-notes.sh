#!/usr/bin/env bash
# Release notes for a tag: what changed since the previous tag, one line per
# commit, grouped by the part of the repo it touches.
# Usage: scripts/release-notes.sh <previous-tag-or-empty> <tag> <firmware-built true|false>
set -euo pipefail
previous=$1 tag=$2 built=$3
range=${previous:+$previous..}$tag

firmware=() integration=() both=() other=()
while read -r sha subject; do
  files=$(git diff-tree --no-commit-id --name-only -r "$sha")
  fw=$(grep -c '^firmware/' <<< "$files" || true)
  ha=$(grep -c -e '^custom_components/' -e '^hacs.json$' <<< "$files" || true)
  line="- $subject (${sha:0:7})"
  if [ "$fw" -gt 0 ] && [ "$ha" -gt 0 ]; then both+=("$line")
  elif [ "$fw" -gt 0 ]; then firmware+=("$line")
  elif [ "$ha" -gt 0 ]; then integration+=("$line")
  else other+=("$line")
  fi
done < <(git log --no-merges --reverse --format='%H %s' "$range")

section() {
  local title=$1; shift
  [ $# -eq 0 ] && return
  printf '### %s\n\n' "$title"
  printf '%s\n' "$@"
  echo
}

echo "## Changes${previous:+ since $previous}"
echo
section "Firmware and integration (update both)" ${both[@]+"${both[@]}"}
section "Firmware" ${firmware[@]+"${firmware[@]}"}
section "Home Assistant integration" ${integration[@]+"${integration[@]}"}
section "Other" ${other[@]+"${other[@]}"}

fw_zip=$(cd dist 2>/dev/null && ls carthing_ma_firmware_*.zip 2>/dev/null || echo "carthing_ma_firmware_$tag.zip")
python3 "$(dirname "$0")/protocol.py" notes
echo "## Downloads"
echo
if [ "$built" = "true" ]; then
  echo "- Firmware: \`$fw_zip\`, built for this release. Flash it with [Terbium](https://terbium.app) (hold 1 + 4 while plugging in, **Local archive**). The pairing and presets are kept."
else
  echo "- Firmware: \`$fw_zip\`, unchanged since $previous. No need to flash it again."
fi
echo "- Home Assistant integration: \`carthing_ma.zip\` (version ${tag#v}). HACS installs it for you."
if [ -n "$previous" ]; then
  echo
  echo "**Full changelog**: https://github.com/Infinitte/carthing-mat/compare/$previous...$tag"
fi
