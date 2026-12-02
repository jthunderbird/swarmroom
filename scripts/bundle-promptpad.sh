#!/bin/sh
# Download the latest promptpad release's single-file web build into internal/pad,
# where it is compiled into the swarmroom binary.
# GitHub limits anonymous API calls per address, and CI runners share addresses, so a token
# (GITHUB_TOKEN or GH_TOKEN) is used when there is one, and the call is retried.
set -eu
dir=$(dirname "$0")/../internal/pad/bundle
api=https://api.github.com/repos/jthunderbird/promptpad/releases/latest
token=${GITHUB_TOKEN:-${GH_TOKEN:-}}
fetch() { # fetch URL [curl args]
  u=$1; shift
  if [ -n "$token" ]; then
    curl -fsSL -H "Authorization: Bearer $token" "$@" "$u"
  else
    curl -fsSL "$@" "$u"
  fi
}
url=""
for try in 1 2 3 4; do
  if json=$(fetch "$api"); then
    url=$(printf '%s' "$json" | grep -o '"browser_download_url": *"[^"]*\.html"' | head -n 1 | sed 's/.*"\(http[^"]*\)"$/\1/')
    [ -n "$url" ] && break
  fi
  echo "promptpad release lookup failed (try $try), retrying" >&2
  sleep $((try * 5))
done
if [ -z "$url" ]; then
  echo "no promptpad .html asset in the latest release" >&2
  exit 1
fi
curl -fsSL --retry 3 "$url" -o "$dir/promptpad.html.tmp"
mv "$dir/promptpad.html.tmp" "$dir/promptpad.html"
basename "$url" .html | sed 's/^promptpad-/v/' > "$dir/VERSION"
echo "bundled promptpad $(cat "$dir/VERSION")"
