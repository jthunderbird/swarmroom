#!/bin/sh
# Download the latest promptpad release's single-file web build into internal/pad,
# where it is compiled into the swarmroom binary.
set -eu
dir=$(dirname "$0")/../internal/pad/bundle
api=https://api.github.com/repos/jthunderbird/promptpad/releases/latest
url=$(curl -fsSL "$api" | grep -o '"browser_download_url": *"[^"]*\.html"' | head -n 1 | sed 's/.*"\(http[^"]*\)"$/\1/')
if [ -z "$url" ]; then
  echo "no promptpad .html asset in the latest release" >&2
  exit 1
fi
curl -fsSL "$url" -o "$dir/promptpad.html.tmp"
mv "$dir/promptpad.html.tmp" "$dir/promptpad.html"
basename "$url" .html | sed 's/^promptpad-/v/' > "$dir/VERSION"
echo "bundled promptpad $(cat "$dir/VERSION")"
