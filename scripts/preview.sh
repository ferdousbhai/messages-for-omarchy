#!/usr/bin/env bash
# The picture of the bar widget and its card (preview.png at the root, which the plugin marketplace shows): drawn
# with no display, on the Omarchy shell's own components and the theme of the day (scripts/bar-widget/preview.qml),
# from made-up lines only. The lines are written here, to a runtime directory of the script's own, and the names in
# them are invented: no sync's real line, no saved chat, the running shell and the bar are never read or touched.
#
#   scripts/preview.sh [out.png]
#
# Needs an Omarchy (its shell's components), quickshell and jq.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$here/..
out=$(realpath -m "${1:-$root/preview.png}")
real=${OMARCHY_SHELL_DIR:-/usr/share/omarchy/shell}
[ -d "$real/Ui" ] && [ -d "$real/Commons" ] || { echo "preview: no Omarchy shell at $real" >&2; exit 1; }
for tool in qs jq; do
  command -v "$tool" >/dev/null || { echo "preview: $tool is required" >&2; exit 1; }
done

# Short: Quickshell puts a socket under the runtime directory, and a socket's path has little room.
work=$(mktemp -d /tmp/messages-look.XXXXXX)
broadway=
cleanup() {
  [ -n "$broadway" ] && kill "$broadway" 2>/dev/null || true
  wait 2>/dev/null || true
  rm -rf "${work:?}"
}
trap cleanup EXIT
mkdir -p "$work/shell" "$work/run/messages" "$work/sys"
chmod 700 "$work/run"
for part in "$real"/*; do
  [ "$(basename "$part")" = shell.qml ] || ln -s "$part" "$work/shell/$(basename "$part")"
done
cp "$here/bar-widget/preview.qml" "$work/shell/shell.qml"
cp -r "$root/plugin" "$work/shell/plugin"

# Lines as the syncs write them (internal/bar), about people who are not.
say() { # messenger accounts-json
  jq -cn --argjson at "$(date +%s)" --arg folder "/home/alex/$1" --argjson accounts "$2" \
    '{at: $at, folder: $folder, accounts: $accounts}' >"$work/run/messages/${1,,}.json"
}
now=$(date +%s)
chat() { # name seconds-ago id from text
  jq -cn --arg name "$1" --argjson at "$((now - $2))" --arg id "$3" --arg from "$4" --arg text "$5" \
    '{name: $name, at: $at, id: $id, from: $from, kind: "text", text: $text}'
}
say WhatsApp "[
  {\"name\":\"Personal\",\"state\":\"connected\",\"unread\":3,\"chats\":[
    $(chat 'Mina Okafor' 60 '15550100@s.whatsapp.net' 'Mina Okafor' 'The table is booked for eight'),
    $(chat 'Book club' 900 '120363000000000001@g.us' 'Omar Haddad' 'Chapters four to nine by Thursday'),
    $(chat 'Saturday hike' 7200 '120363000000000002@g.us' 'Lena Park' 'Bring a rain jacket')]},
  {\"name\":\"Work\",\"state\":\"connected\",\"unread\":1,\"chats\":[
    $(chat 'Design review' 3600 '120363000000000003@g.us' 'Tomás Rey' 'Moved to Friday at ten')]}]"
say Telegram "[{\"name\":\"Alex\",\"state\":\"connected\",\"unread\":1,\"chats\":[
  $(chat 'Noor Haddad' 300 'user7' 'Noor Haddad' 'Did the parcel arrive?')],\"waiting\":1,\"screener\":[{\"name\":\"Free Coins Daily\",\"at\":$((now - 5000))}]}]"
say Signal '[{"name":"Alex","state":"connected","unread":0}]'

# The path holds only what the widget needs to look for the tools, none of them, and a stand-in for the Messages
# app, which is what the card opens where it is installed.
for tool in sh mkdir; do ln -s "$(command -v "$tool")" "$work/sys/$tool"; done
printf '#!/bin/sh\n' >"$work/sys/messages"
chmod +x "$work/sys/messages"
# A Quickshell built with GTK exits where GTK finds no display: it gets a broadway display of its own.
gdk=()
if command -v broadwayd >/dev/null; then
  XDG_RUNTIME_DIR="$work/run" broadwayd :49 >/dev/null 2>&1 &
  broadway=$!
  gdk=(GDK_BACKEND=broadway BROADWAY_DISPLAY=:49)
fi
# The home stays, for the theme of the day; nothing is written to it. Four pixels to the point, for a picture wide
# enough to be shown large.
qs=$(command -v qs)
timeout 60 env -u WAYLAND_DISPLAY -u DISPLAY XDG_RUNTIME_DIR="$work/run" PATH="$work/sys" MESSAGES_PREVIEW_OUT="$work/preview.png" \
  "${gdk[@]}" QT_QPA_PLATFORM=offscreen QT_QUICK_BACKEND=software QT_QPA_PLATFORMTHEME= QT_STYLE_OVERRIDE= \
  QT_SCALE_FACTOR="${MESSAGES_PREVIEW_SCALE:-4}" "$qs" --no-color -p "$work/shell" >"$work/log" 2>&1 || true
if ! grep -q PREVIEW_SAVED "$work/log" || [ ! -s "$work/preview.png" ]; then
  cat "$work/log" >&2
  echo "preview: the widget did not draw" >&2
  exit 1
fi
grep -E 'WARN|ERROR' "$work/log" | grep -F "$work/shell/plugin" >&2 || true
cp "$work/preview.png" "$out"
chmod 644 "$out"
echo "picture: $out"
