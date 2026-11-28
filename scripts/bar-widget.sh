#!/usr/bin/env bash
# The bar widget (manifest.json, plugin/) follows the line each messenger's sync writes (internal/bar) by the
# files' changes, with no timer that polls: it is linted, then run in a Quickshell of its own, with no display, on
# stand-ins for the two types it takes from the Omarchy shell (scripts/bar-widget/qs/Ui) and the one it reads its
# words through (scripts/bar-widget/qs/Commons), and handed lines as the sync writes them. Each has to show within
# seconds, the first one too, written to a folder that was not there as the widget started; and a line left to go
# old has to read as a sync gone, with nothing written.
#
#   scripts/bar-widget.sh
#
# Needs quickshell and qmllint (Arch: quickshell, qt6-declarative). The runtime directory is the test's own: the
# running shell and the real sync's line are never read.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$here/..
plugin=$root/plugin
# Qt 6's, which Arch keeps out of PATH; a plain `qmllint` may be an older Qt's, with other options.
qmllint=/usr/lib/qt6/bin/qmllint
[ -x "$qmllint" ] || qmllint=qmllint6
for tool in qs "$qmllint" jq; do
  command -v "$tool" >/dev/null || { echo "bar-widget: $tool is required" >&2; exit 1; }
done

# Every warning is an error here: QML reports a property that does not exist only as the file loads.
"$qmllint" -W 0 -I "$here/bar-widget" "$plugin/Widget.qml"
jq -e '.entryPoints.barWidget == "plugin/Widget.qml"' "$root/manifest.json" >/dev/null
bash -n "$plugin/setup.sh"
# Every catalog is a flat object of strings, and English has every word the widget asks for.
for catalog in "$plugin"/i18n/*.json; do
  jq -e 'type == "object" and all(.[]; type == "string")' "$catalog" >/dev/null \
    || { echo "bar-widget: $catalog is not a flat catalog" >&2; exit 1; }
done
while IFS= read -r key; do
  jq -e --arg k "$key" 'has($k)' "$plugin/i18n/en.json" >/dev/null \
    || { echo "bar-widget: en.json lacks '$key'" >&2; exit 1; }
done < <(grep -o 'strings\.t("[^"]*"' "$plugin/Widget.qml" | sed 's/.*("//; s/"$//' | grep -v '\.$' | sort -u)
for state in connected connecting unlinked stopped; do
  jq -e --arg k "state.$state" 'has($k)' "$plugin/i18n/en.json" >/dev/null \
    || { echo "bar-widget: en.json lacks 'state.$state'" >&2; exit 1; }
done
# Omarchy's own check of the manifest, where there is an Omarchy. It takes the folder a plugin is installed as:
# the repository, without what a plugin must not hold (the checkout's own links and build output).
if command -v omarchy-plugin-validate >/dev/null; then
  as_installed=$(mktemp -d /tmp/messages-plugin.XXXXXX)
  cp -r "$root/manifest.json" "$plugin" "$as_installed/"
  omarchy-plugin-validate "$as_installed" >/dev/null || { rm -rf "$as_installed"; exit 1; }
  rm -rf "$as_installed"
fi
# A timer that repeats is a poll.
if grep -n 'repeat: *true' "$plugin/Widget.qml"; then
  echo "bar-widget: the widget polls" >&2
  exit 1
fi

# Short: Quickshell puts a socket under the runtime directory, and a socket's path has little room.
work=$(mktemp -d /tmp/messages-bar.XXXXXX)
shell=
broadway=
cleanup() {
  [ -n "$shell" ] && kill "$shell" 2>/dev/null || true
  [ -n "$broadway" ] && kill "$broadway" 2>/dev/null || true
  wait 2>/dev/null || true
  rm -rf "${work:?}"
}
trap cleanup EXIT
mkdir -p "$work/shell/Ui" "$work/shell/Commons" "$work/shell/i18n" "$work/run" "$work/home"
chmod 700 "$work/run"
cp "$plugin/Widget.qml" "$here/bar-widget/shell.qml" "$work/shell/"
cp "$plugin/i18n/"*.json "$work/shell/i18n/"
cp "$here/bar-widget/qs/Ui/"*.qml "$work/shell/Ui/"
cp "$here/bar-widget/qs/Commons/"*.qml "$work/shell/Commons/"

# A Quickshell built with GTK (Omarchy's, from 0.3.2.r7) exits where GTK finds no display, offscreen or not: it
# gets a broadway display of its own, which nothing shows.
gdk=()
if command -v broadwayd >/dev/null; then
  XDG_RUNTIME_DIR="$work/run" broadwayd :48 >/dev/null 2>&1 &
  broadway=$!
  gdk=(GDK_BACKEND=broadway BROADWAY_DISPLAY=:48)
fi
env -u WAYLAND_DISPLAY -u DISPLAY HOME="$work/home" XDG_RUNTIME_DIR="$work/run" XDG_CACHE_HOME="$work/home/cache" \
  XDG_CONFIG_HOME="$work/home/config" XDG_STATE_HOME="$work/home/state" XDG_DATA_HOME="$work/home/data" \
  "${gdk[@]}" QT_QPA_PLATFORM=offscreen qs --no-color -p "$work/shell" >"$work/log" 2>&1 &
shell=$!

# A line as a sync writes it: whole beside the file, then moved over it.
say() { # messenger accounts-json [age-in-seconds]
  mkdir -p "$work/run/messages"
  printf '{"at":%s,"folder":"/home/alex/%s","accounts":%s}' $(($(date +%s) - ${3:-0})) "$1" "$2" \
    >"$work/run/messages/$1.json.part"
  mv "$work/run/messages/$1.json.part" "$work/run/messages/$1.json"
}
# What the widget last said has to become `standing | tooltip` within the seconds given: far less than the half
# minute a poll took.
shows() { # seconds expected
  local last=
  for _ in $(seq $(($1 * 10))); do
    last=$(sed -n 's/.*standing: //p' "$work/log" | tail -n 1)
    [ "$last" = "$2" ] && return
    kill -0 "$shell" 2>/dev/null || break
    sleep 0.1
  done
  echo "bar-widget: expected '$2', the widget says '$last'" >&2
  cat "$work/log" >&2
  exit 1
}
none='stopped dim | Messages: not saving, click to set up'

# No sync has written yet, and the folder is not there: the widget makes the folder to watch for the first line.
shows 10 "$none"
for _ in $(seq 100); do
  [ -d "$work/run/messages" ] && break
  sleep 0.1
done
[ -d "$work/run/messages" ] || { echo "bar-widget: the widget did not make the folder it watches" >&2; exit 1; }
# so that the watches are set before the first line, as they are long before a sync's
sleep 0.5

# One messenger, one account: it speaks for itself.
say whatsapp '[{"name":"+15551234567","state":"connecting","unread":0}]'
shows 5 'connecting dim | WhatsApp: connecting'
say whatsapp '[{"name":"+15551234567","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: saving'
# Unread chats light it, in the bar's own active colour.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":3}]'
shows 5 'unread lit | WhatsApp: 3 unread'
say whatsapp '[{"name":"+15551234567","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: saving'

# Several accounts are named, and their unread chats add up.
say whatsapp '[{"name":"Personal","state":"connected","unread":2},{"name":"Work","state":"connected","unread":0}]'
shows 5 'unread lit | WhatsApp: Personal 2 unread, Work saving'
# One that was unlinked wants a person, whatever the others say.
say whatsapp '[{"name":"Personal","state":"connected","unread":2},{"name":"Work","state":"unlinked","unread":0}]'
shows 5 'attention lit | WhatsApp: Personal 2 unread, Work unlinked, click to link it again'
say whatsapp '[{"name":"Personal","state":"stopped","unread":0}]'
shows 5 'attention lit | WhatsApp: stopped, its doctor command says why'

# A second messenger is shown beside the first as soon as its own sync writes, and counts the same way.
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: saving'
say telegram '[{"name":"Alex","state":"connected","unread":1}]'
shows 5 'unread lit | WhatsApp: saving · Telegram: 1 unread'
say signal '[{"name":"+15551234567","state":"connecting","unread":0}]'
shows 5 'unread lit | WhatsApp: saving · Signal: connecting · Telegram: 1 unread'
# One that ends removes its line, and leaves the others on show.
rm "$work/run/messages/telegram.json" "$work/run/messages/signal.json"
shows 5 'saving | WhatsApp: saving'

# A line from an older or newer tool: a field that is missing counts as empty, one that is new is passed over,
# and a state this widget has no word for is shown as the sync wrote it.
say whatsapp '[{"name":"Personal","state":"connected","pinned":true}]'
shows 5 'saving | WhatsApp: saving'
say whatsapp '[{"name":"Personal","state":"napping","unread":0},{"name":"Work","state":"connected","unread":0}]'
shows 5 'connecting dim | WhatsApp: Personal napping, Work saving'

# A sync that was killed: its last line is two seconds from old, and nothing more is written.
say whatsapp '[{"name":"Personal","state":"connected","unread":1}]' 118
shows 5 'unread lit | WhatsApp: 1 unread'
shows 6 "$none"
# One that comes back is believed at once.
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: saving'
# A line that is no JSON reads as no sync, not as the one before.
printf 'half a li' >"$work/run/messages/whatsapp.json"
shows 5 "$none"

# An account's name is its folder's, which anyone can rename: markup in it is shown as text, never read as a tag
# by the bar's tooltip.
say whatsapp '[{"name":"<img src=x>","state":"connected","unread":0},{"name":"Work","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: ‹img src=x› saving, Work saving'
# The words come from the catalog, and follow it as it changes.
jq '.["state.connected"] = "up to date" | .messenger = "%1 says: %2"' "$plugin/i18n/en.json" \
  >"$work/shell/i18n/en.json.part"
mv "$work/shell/i18n/en.json.part" "$work/shell/i18n/en.json"
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp says: up to date'

# With an Omarchy installed, once more on the shell's own BarWidget, WidgetButton and Translations in place of the
# stand-ins: the widget has to load on them without an error and say the same of two messengers. This is the
# nearest thing to the bar itself that needs no display, and it is what tells of a shell that changed under us.
real=${OMARCHY_SHELL_DIR:-/usr/share/omarchy/shell}
if [ -d "$real/Ui" ] && [ -d "$real/Commons" ]; then
  kill "$shell" 2>/dev/null || true
  wait "$shell" 2>/dev/null || true
  rm -rf "$work/shell" "$work/run/messages" "$work/log"
  mkdir -p "$work/shell/i18n-messages"
  for part in "$real"/*; do
    [ "$(basename "$part")" = shell.qml ] || ln -s "$part" "$work/shell/$(basename "$part")"
  done
  # Under a name of its own, beside the shell's files; its words beside it.
  sed 's#Qt.resolvedUrl("i18n")#Qt.resolvedUrl("i18n-messages")#' "$plugin/Widget.qml" >"$work/shell/MessagesWidget.qml"
  cp "$plugin/i18n/"*.json "$work/shell/i18n-messages/"
  sed 's/^  Widget {/  MessagesWidget {/' "$here/bar-widget/shell.qml" >"$work/shell/shell.qml"
  env -u WAYLAND_DISPLAY -u DISPLAY HOME="$work/home" XDG_RUNTIME_DIR="$work/run" XDG_CACHE_HOME="$work/home/cache" \
    XDG_CONFIG_HOME="$work/home/config" XDG_STATE_HOME="$work/home/state" XDG_DATA_HOME="$work/home/data" \
    "${gdk[@]}" QT_QPA_PLATFORM=offscreen qs --no-color -p "$work/shell" >"$work/log" 2>&1 &
  shell=$!
  shows 15 "$none"
  for _ in $(seq 100); do
    [ -d "$work/run/messages" ] && break
    sleep 0.1
  done
  sleep 0.5
  say whatsapp '[{"name":"Personal","state":"connected","unread":2},{"name":"Work","state":"connected","unread":0}]'
  shows 8 'unread lit | WhatsApp: Personal 2 unread, Work saving'
  say telegram '[{"name":"Alex","state":"connected","unread":0}]'
  shows 8 'unread lit | WhatsApp: Personal 2 unread, Work saving · Telegram: saving'
  if grep -E 'Failed to load|is not installed|unavailable|TypeError|ReferenceError' "$work/log"; then
    echo "bar-widget: the widget did not load cleanly on the Omarchy shell at $real" >&2
    exit 1
  fi
  echo "bar-widget: also passed on the Omarchy shell at $real"
else
  echo "bar-widget: no Omarchy shell at $real, so only the stand-ins were tried"
fi

echo "bar-widget: passed"
