#!/usr/bin/env bash
# The bar widget (manifest.json, plugin/) follows the line each messenger's sync writes (internal/bar) by the
# files' changes, with no timer that polls: it is linted, then run in a Quickshell of its own, with no display, on
# stand-ins for the types it takes from the Omarchy shell (scripts/bar-widget/qs/Ui) and the ones it reads its
# words and sizes through (scripts/bar-widget/qs/Commons), and handed lines as the sync writes them. Each has to
# show within seconds, the first one too, written to a folder that was not there as the widget started; and a line
# left to go old has to read as a sync gone, with nothing written.
#
# The card a click drops from the bar (plugin/Card.qml) is built there too, and every text it holds is read back:
# its summary, each account, the names of the chats with unread messages, its buttons, and what they run. A name is
# someone else's to choose: one shaped like markup has to stay the text it is, and none may reach a command.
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
"$qmllint" -W 0 -I "$here/bar-widget" "$plugin/Widget.qml" "$plugin/Card.qml"
jq -e '.entryPoints.barWidget == "plugin/Widget.qml"' "$root/manifest.json" >/dev/null
# The plugin marketplace takes a name, author and license of at most 120 characters, a description of at most 500,
# an id of at most 128 and a version of at most 64.
jq -e '(.name | length) <= 120 and (.author | length) <= 120 and (.license | length) <= 120 and (.description | length) <= 500
  and (.id | length) <= 128 and (.version | length) <= 64' "$root/manifest.json" >/dev/null \
  || { echo "bar-widget: manifest.json: a field is longer than the plugin marketplace takes" >&2; exit 1; }
bash -n "$plugin/setup.sh"
bash -n "$plugin/open.sh"
# Every catalog is a flat object of strings, or for a string that counts, of the forms its language has; and English
# has every word the widget and its card ask for.
for catalog in "$plugin"/i18n/*.json; do
  jq -e 'type == "object" and all(.[]; type == "string" or (type == "object" and has("other") and all(.[]; type == "string")))' \
    "$catalog" >/dev/null || { echo "bar-widget: $catalog is not a flat catalog" >&2; exit 1; }
done
while IFS= read -r key; do
  jq -e --arg k "$key" 'has($k)' "$plugin/i18n/en.json" >/dev/null \
    || { echo "bar-widget: en.json lacks '$key'" >&2; exit 1; }
done < <(grep -ohE '(strings|words)\.tn?\("[^"]*"' "$plugin"/*.qml | sed 's/.*("//; s/"$//' | grep -v '\.$' | sort -u)
for state in connected connecting unlinked stopped; do
  for key in "state.$state" "card.state.$state"; do
    jq -e --arg k "$key" 'has($k)' "$plugin/i18n/en.json" >/dev/null \
      || { echo "bar-widget: en.json lacks '$key'" >&2; exit 1; }
  done
done
# A text reads its words as markup unless told not to, and the card's words are other people's: every Text the
# plugin writes says it is plain, on its next line.
for qml in "$plugin"/*.qml; do
  if awk '/(^|[^A-Za-z_.])Text \{/ { getline next_line; if (next_line !~ /textFormat: Text\.PlainText/) { print FILENAME ":" NR ": " $0; bad = 1 } } END { exit !bad }' "$qml"; then
    echo "bar-widget: a Text that is not plain text" >&2
    exit 1
  fi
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
if grep -n 'repeat: *true' "$plugin"/*.qml; then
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
mkdir -p "$work/shell/Ui" "$work/shell/Commons" "$work/run" "$work/home" "$work/bin" "$work/sys" "$work/stubs"
chmod 700 "$work/run"
cp "$here/bar-widget/shell.qml" "$work/shell/"
cp -r "$plugin" "$work/shell/plugin"
cp "$here/bar-widget/qs/Ui/"* "$work/shell/Ui/"
cp "$here/bar-widget/qs/Commons/"* "$work/shell/Commons/"

# What the card runs to open a messenger's app (plugin/open.sh), with stand-ins for Omarchy's launchers that only
# say what they were asked: each messenger is started as Omarchy starts it, and where it cannot be, its folder is
# opened instead.
for stub in omarchy-launch-or-focus-webapp omarchy-launch-or-focus omarchy-launch-signal xdg-open Telegram; do
  printf '#!/bin/sh\necho "%s $*"\n' "$stub" >"$work/stubs/$stub"
  chmod +x "$work/stubs/$stub"
done
opens() { # path expected-output arguments...
  local path=$1 expected=$2 got
  shift 2
  got=$(PATH="$path" /bin/bash "$plugin/open.sh" "$@" 2>&1) || true
  [ "$got" = "$expected" ] || { echo "bar-widget: open.sh $* gives '$got', expected '$expected'" >&2; exit 1; }
}
mkdir -p "$work/saved" "$work/bare"
for tool in xdg-open; do ln -s "$work/stubs/$tool" "$work/bare/$tool"; done
opens "$work/stubs" 'omarchy-launch-or-focus-webapp WhatsApp https://web.whatsapp.com/' whatsapp "$work/saved"
opens "$work/stubs" 'omarchy-launch-or-focus org.telegram.desktop uwsm-app -- Telegram' telegram "$work/saved"
# Omarchy's own way with Signal installs Signal Desktop where there is none: only where there is one.
if [ -x /usr/bin/signal-desktop ]; then
  opens "$work/stubs" 'omarchy-launch-signal ' signal "$work/saved"
else
  opens "$work/stubs" "xdg-open $work/saved" signal "$work/saved"
fi
# No launcher: the folder, if there is one.
for messenger in whatsapp telegram signal; do
  opens "$work/bare" "xdg-open $work/saved" "$messenger" "$work/saved"
  opens "$work/bare" "open.sh: no app for $messenger here, and no folder to open instead" "$messenger" "$work/gone"
done
opens "$work/stubs" "open.sh: whatsapp, telegram or signal, not 'x; touch $work/pwned'" "x; touch $work/pwned" "$work/saved"
[ ! -e "$work/pwned" ] || { echo "bar-widget: open.sh ran its argument" >&2; exit 1; }

# The widget asks which tools are installed by their names on the path: the path it runs with here holds what it
# needs for that and, in bin, only the tools the test puts there.
for tool in sh mkdir; do ln -s "$(command -v "$tool")" "$work/sys/$tool"; done
qs=$(command -v qs)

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
  PATH="$work/bin:$work/sys" MESSAGES_TEST_BAR=1 \
  "${gdk[@]}" QT_QPA_PLATFORM=offscreen "$qs" --no-color -p "$work/shell" >"$work/log" 2>&1 &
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
# The same for what the card reads, text after text, and for the last command the widget handed the bar.
last() { # what seconds expected
  local got=
  for _ in $(seq $(($2 * 10))); do
    got=$(sed -n "s/.*$1: //p" "$work/log" | tail -n 1)
    [ "$got" = "$3" ] && return
    kill -0 "$shell" 2>/dev/null || break
    sleep 0.1
  done
  echo "bar-widget: expected $1 '$3', the widget says '$got'" >&2
  cat "$work/log" >&2
  exit 1
}
reads() { last card "$1" "$2"; }
ran() { last ran "$1" "$2"; }
# Asks the shell the widget runs in to do something (scripts/bar-widget/shell.qml).
ask() {
  printf '%s\n' "$1" >"$work/run/messages-test.part"
  mv "$work/run/messages-test.part" "$work/run/messages-test"
}
# A text the card would read as markup fails, whenever it was shown.
plain() {
  if grep -n 'RICH(' "$work/log"; then
    echo "bar-widget: the card reads a name as markup" >&2
    exit 1
  fi
}
none='stopped dim | Messages: not saving'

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
shows 5 'saving | WhatsApp: connected'
# Unread chats light it, in the bar's own active colour.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":3}]'
shows 5 'unread lit | WhatsApp: 3 unread'
say whatsapp '[{"name":"+15551234567","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: connected'

# Several accounts are named, and their unread chats add up.
say whatsapp '[{"name":"Personal","state":"connected","unread":2},{"name":"Work","state":"connected","unread":0}]'
shows 5 'unread lit | WhatsApp: Personal 2 unread, Work connected'
# One that was unlinked wants a person, whatever the others say.
say whatsapp '[{"name":"Personal","state":"connected","unread":2},{"name":"Work","state":"unlinked","unread":0}]'
shows 5 'attention lit | WhatsApp: Personal 2 unread, Work needs linking'
say whatsapp '[{"name":"Personal","state":"stopped","unread":0}]'
shows 5 'attention lit | WhatsApp: stopped, its doctor command says why'

# A second messenger is shown beside the first as soon as its own sync writes, and counts the same way.
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: connected'
say telegram '[{"name":"Alex","state":"connected","unread":1}]'
shows 5 'unread lit | WhatsApp: connected · Telegram: 1 unread'
say signal '[{"name":"+15551234567","state":"connecting","unread":0}]'
shows 5 'unread lit | WhatsApp: connected · Signal: connecting · Telegram: 1 unread'
# One that ends removes its line, and leaves the others on show.
rm "$work/run/messages/telegram.json" "$work/run/messages/signal.json"
shows 5 'saving | WhatsApp: connected'

# A line from an older or newer tool: a field that is missing counts as empty, one that is new is passed over,
# and a state this widget has no word for is shown as the sync wrote it.
say whatsapp '[{"name":"Personal","state":"connected","pinned":true}]'
shows 5 'saving | WhatsApp: connected'
say whatsapp '[{"name":"Personal","state":"napping","unread":0},{"name":"Work","state":"connected","unread":0}]'
shows 5 'connecting dim | WhatsApp: Personal napping, Work connected'

# A sync that was killed: its last line is two seconds from old, and nothing more is written.
say whatsapp '[{"name":"Personal","state":"connected","unread":1}]' 118
shows 5 'unread lit | WhatsApp: 1 unread'
shows 6 "$none"
# One that comes back is believed at once.
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: connected'
# A line that is no JSON reads as no sync, not as the one before.
printf 'half a li' >"$work/run/messages/whatsapp.json"
shows 5 "$none"

# The card a click drops from the bar. Its buttons hand the bar a command; here they are clicked by what they read.
there=$work/shell/plugin
setup="omarchy-launch-floating-terminal-with-presentation 'bash '\\''$there/setup.sh'\\'''"
rm "$work/run/messages/whatsapp.json"
shows 5 "$none"
# Nothing is installed and nothing saves: the setup says where to get a tool.
reads 5 'Messages | NO MESSENGER IS INSTALLED | Set up'
ask 'click Set up'
ran 5 "$setup"
# One account, nothing unread: what it is, how it stands, and the two ways in.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":0}]'
reads 5 'Messages | ALL CONNECTED | WhatsApp | +15551234567 | connected | Open WhatsApp | Folder'
ask 'click Open WhatsApp'
ran 5 "bash '$there/open.sh' whatsapp '/home/alex/whatsapp'"
ask 'click Folder'
ran 5 "xdg-open '/home/alex/whatsapp'"
# Unread chats are named, the first the sync names first; one more than it names is counted.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":3,"chats":[{"name":"Dana Lee"},{"name":"Book club"}]}]'
reads 5 'Messages | 3 UNREAD CHATS · ALL CONNECTED | WhatsApp | +15551234567 | 3 unread | Dana Lee | Book club | and 1 more | Open WhatsApp | Folder'
# A click on a chat opens the messenger's app, and no name is part of what runs.
ask 'click Book club'
ran 5 "bash '$there/open.sh' whatsapp '/home/alex/whatsapp'"
# A tool from before the names says how many and no more: the count stands alone.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":3}]'
reads 5 'Messages | 3 UNREAD CHATS · ALL CONNECTED | WhatsApp | +15551234567 | 3 unread | Open WhatsApp | Folder'
# Names that are no names are passed over, whatever shape the line gives them.
say whatsapp '[{"name":"Personal","state":"connected","unread":2,"chats":[null,7,{"name":9},{"name":""},{"title":"x"},{"name":"Sam"}]},{"name":"Work","state":"connected","unread":1,"chats":"Noor"}]'
reads 5 'Messages | 3 UNREAD CHATS · ALL CONNECTED | WhatsApp | Personal | 2 unread | Sam | and 1 more | Work | 1 unread | Open WhatsApp | Folder'
# A name is someone else's to choose: markup in an account's or a chat's stays the text it is, a quote ends
# nothing, and a long one is cut. Clicking it runs the same command as any other.
long=$(printf 'x%.0s' $(seq 300))
say whatsapp "$(jq -cn --arg long "$long" --arg quote "'; touch $work/pwned; '" \
  '[{name:"<img src=x>",state:"connected",unread:3,chats:[{name:"<b>Bold</b> <img src=\"file:///etc/passwd\">"},{name:$quote},{name:$long}]}]')"
reads 5 "Messages | 3 UNREAD CHATS · ALL CONNECTED | WhatsApp | <img src=x> | 3 unread | <b>Bold</b> <img src=\"file:///etc/passwd\"> | '; touch $work/pwned; ' | ${long:0:120} | Open WhatsApp | Folder"
ask "click '; touch $work/pwned; '"
ran 5 "bash '$there/open.sh' whatsapp '/home/alex/whatsapp'"
plain
# More unread chats than the card has room for: the first eight, and how many more.
say whatsapp "$(jq -cn '[{name:"Personal",state:"connected",unread:25,chats:[range(1;21) | {name:"Chat \(.)"}]}]')"
reads 5 'Messages | 25 UNREAD CHATS · ALL CONNECTED | WhatsApp | Personal | 25 unread | Chat 1 | Chat 2 | Chat 3 | Chat 4 | Chat 5 | Chat 6 | Chat 7 | Chat 8 | and 17 more | Open WhatsApp | Folder'
# An account to link again comes first in the summary and has its button, which runs the setup.
say whatsapp '[{"name":"Personal","state":"connected","unread":1,"chats":[{"name":"Dana Lee"}]},{"name":"Work","state":"unlinked","unread":0}]'
reads 5 'Messages | WHATSAPP NEEDS LINKING · 1 UNREAD CHAT | WhatsApp | Personal | 1 unread | Dana Lee | Work | needs linking | Open WhatsApp | Folder | Link account'
ask 'click Link account'
ran 5 "$setup"
# One that stopped says where the reason is.
say whatsapp '[{"name":"Personal","state":"stopped","unread":0}]'
reads 5 'Messages | WHATSAPP STOPPED | WhatsApp | Personal | stopped | Run wacli doctor in a terminal to see why. | Open WhatsApp | Folder'
# Two messengers, each with its own section, in the bar's order.
say whatsapp '[{"name":"Personal","state":"connected","unread":2,"chats":[{"name":"Dana Lee"},{"name":"Book club"}]}]'
say telegram '[{"name":"Alex","state":"connected","unread":1,"chats":[{"name":"Noor Haddad"}]}]'
reads 5 'Messages | 3 UNREAD CHATS · ALL CONNECTED | WhatsApp | Personal | 2 unread | Dana Lee | Book club | Open WhatsApp | Folder | Telegram | Alex | 1 unread | Noor Haddad | Open Telegram | Folder'
ask 'click Noor Haddad'
ran 5 "bash '$there/open.sh' telegram '/home/alex/telegram'"
# A messenger whose tool is installed and whose sync is not running is there to be turned on. The widget looks for
# the tools as the card opens.
rm "$work/run/messages/telegram.json"
printf '#!/bin/sh\n' >"$work/bin/sigcli"
chmod +x "$work/bin/sigcli"
ask look
reads 5 'Messages | 2 UNREAD CHATS · SIGNAL NOT SAVING | WhatsApp | Personal | 2 unread | Dana Lee | Book club | Open WhatsApp | Folder | Signal | Not saving | Open Signal | Turn on'
ask 'click Turn on'
ran 5 "$setup"
rm "$work/run/messages/whatsapp.json"
reads 5 'Messages | NOTHING IS SAVING | Signal | Not saving | Open Signal | Turn on'
rm "$work/bin/sigcli"
ask look
reads 5 'Messages | NO MESSENGER IS INSTALLED | Set up'
plain
[ ! -e "$work/pwned" ] || { echo "bar-widget: a chat's name was run" >&2; exit 1; }

# An account's name is its folder's, which anyone can rename: markup in it is shown as text, never read as a tag
# by the bar's tooltip.
say whatsapp '[{"name":"<img src=x>","state":"connected","unread":0},{"name":"Work","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: ‹img src=x› connected, Work connected'
# The words come from the catalog, and follow it as it changes.
jq '.["state.connected"] = "up to date" | .messenger = "%1 says: %2"' "$plugin/i18n/en.json" \
  >"$work/shell/plugin/i18n/en.json.part"
mv "$work/shell/plugin/i18n/en.json.part" "$work/shell/plugin/i18n/en.json"
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp says: up to date'

# With an Omarchy installed, once more on the shell's own components in place of the stand-ins: the widget and its
# card have to load on them without an error, say the same of two messengers, and read the same, a name shaped like
# markup too. This is the nearest thing to the bar itself that needs no display, and it is what tells of a shell
# that changed under us. (The shell's own button asks more of a bar than the test has, so nothing is clicked here.)
real=${OMARCHY_SHELL_DIR:-/usr/share/omarchy/shell}
if [ -d "$real/Ui" ] && [ -d "$real/Commons" ]; then
  kill "$shell" 2>/dev/null || true
  wait "$shell" 2>/dev/null || true
  rm -rf "$work/shell" "$work/run/messages" "$work/log"
  mkdir -p "$work/shell"
  for part in "$real"/*; do
    [ "$(basename "$part")" = shell.qml ] || ln -s "$part" "$work/shell/$(basename "$part")"
  done
  cp "$here/bar-widget/shell.qml" "$work/shell/"
  cp -r "$plugin" "$work/shell/plugin"
  env -u WAYLAND_DISPLAY -u DISPLAY HOME="$work/home" XDG_RUNTIME_DIR="$work/run" XDG_CACHE_HOME="$work/home/cache" \
    XDG_CONFIG_HOME="$work/home/config" XDG_STATE_HOME="$work/home/state" XDG_DATA_HOME="$work/home/data" \
    PATH="$work/bin:$work/sys" \
    "${gdk[@]}" QT_QPA_PLATFORM=offscreen "$qs" --no-color -p "$work/shell" >"$work/log" 2>&1 &
  shell=$!
  shows 15 "$none"
  for _ in $(seq 100); do
    [ -d "$work/run/messages" ] && break
    sleep 0.1
  done
  sleep 0.5
  reads 8 'Messages | NO MESSENGER IS INSTALLED | Set up'
  say whatsapp '[{"name":"Personal","state":"connected","unread":2,"chats":[{"name":"Dana Lee"},{"name":"<img src=x>"}]},{"name":"Work","state":"unlinked","unread":0}]'
  shows 8 'attention lit | WhatsApp: Personal 2 unread, Work needs linking'
  reads 8 'Messages | WHATSAPP NEEDS LINKING · 2 UNREAD CHATS | WhatsApp | Personal | 2 unread | Dana Lee | <img src=x> | Work | needs linking | Open WhatsApp | Folder | Link account'
  say telegram '[{"name":"<b>Alex</b>","state":"connected","unread":0}]'
  shows 8 'attention lit | WhatsApp: Personal 2 unread, Work needs linking · Telegram: connected'
  reads 8 'Messages | WHATSAPP NEEDS LINKING · 2 UNREAD CHATS | WhatsApp | Personal | 2 unread | Dana Lee | <img src=x> | Work | needs linking | Open WhatsApp | Folder | Link account | Telegram | <b>Alex</b> | connected | Open Telegram | Folder'
  plain
  if grep -E 'Failed to load|is not installed|unavailable|TypeError|ReferenceError|is not a type|Unable to assign|non-existent property' "$work/log"; then
    echo "bar-widget: the widget did not load cleanly on the Omarchy shell at $real" >&2
    exit 1
  fi
  echo "bar-widget: also passed on the Omarchy shell at $real"
else
  echo "bar-widget: no Omarchy shell at $real, so only the stand-ins were tried"
fi

echo "bar-widget: passed"
