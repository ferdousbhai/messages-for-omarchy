#!/usr/bin/env bash
# The bar widget (manifest.json, plugin/) follows the line each messenger's sync writes (internal/bar) by the
# files' changes, with no timer that polls: it is linted, then run in a Quickshell of its own, with no display, on
# stand-ins for the types it takes from the Omarchy shell (scripts/bar-widget/qs/Ui) and the ones it reads its
# words and sizes through (scripts/bar-widget/qs/Commons), and handed lines as the sync writes them. Each has to
# show within seconds, the first one too, written to a folder that was not there as the widget started; and a line
# left to go old has to read as a sync gone, with nothing written.
#
# The card a click drops from the bar (plugin/Card.qml) is built there too, and every text it holds is read back:
# its summary, the chats with unread messages and the start of what was said, its buttons, and what they run. A name
# is someone else's to choose: one shaped like markup has to stay the text it is, and none may reach a command. Where
# no tool or no app is installed, its button opens the install page, a fixed address, with xdg-open (a stand-in).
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
  jq -e --arg k "state.$state" 'has($k)' "$plugin/i18n/en.json" >/dev/null \
    || { echo "bar-widget: en.json lacks 'state.$state'" >&2; exit 1; }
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

# What the card runs to open the Messages app (plugin/open.sh), with stand-ins that only say what they were asked:
# the app as the launcher starts one, at its Screener or at one chat by the link for it. A chat is named by its
# messenger, its account's folder and its ID, and whatever is in those, the app is handed one argument.
printf '#!/bin/sh\nfor a in "$@"; do printf "[%%s]" "$a"; done; echo\n' >"$work/stubs/uwsm-app"
printf '#!/bin/sh\nexec "$@"\n' >"$work/stubs/setsid"
printf '#!/bin/sh\n' >"$work/stubs/messages"
chmod +x "$work/stubs/uwsm-app" "$work/stubs/setsid" "$work/stubs/messages"
opens() { # path expected-output arguments...
  local path=$1 expected=$2 got
  shift 2
  got=$(PATH="$path" /bin/bash "$plugin/open.sh" "$@" 2>&1) || true
  [ "$got" = "$expected" ] || { echo "bar-widget: open.sh $* gives '$got', expected '$expected'" >&2; exit 1; }
}
mkdir -p "$work/bare"
opens "$work/stubs" '[--][messages]'
opens "$work/stubs" '[--][messages][messages:screener]' screener
opens "$work/stubs" '[--][messages][messages:chat/whatsapp/%2B15551234567/14155550100%40s.whatsapp.net]' chat whatsapp +15551234567 14155550100@s.whatsapp.net
opens "$work/stubs" '[--][messages][messages:chat/telegram/Personal/user7]' chat telegram Personal user7
for messenger in google-messages imessage; do
  opens "$work/stubs" "[--][messages][messages:chat/$messenger/Phone/%2B15550101]" chat "$messenger" Phone +15550101
done
# An account's folder is its owner's to name, and an ID is the line's: neither is ever more than a part of the link.
opens "$work/stubs" "[--][messages][messages:chat/signal/My%20%27Home%27%20%C3%A9/--version%3B%20touch%20${work//\//%2F}%2Fpwned]" \
  chat signal "My 'Home' é" "--version; touch $work/pwned"
opens "$work/stubs" "open.sh: whatsapp, telegram, signal, google-messages or imessage, not 'icq'" chat icq Home 1
opens "$work/stubs" "open.sh: not an account's folder and a chat's ID" chat whatsapp Home ''
opens "$work/stubs" "open.sh: not an account's folder and a chat's ID" chat whatsapp "$(printf 'a\nb')" 1
opens "$work/stubs" "open.sh: not an account's folder and a chat's ID" chat whatsapp Home "$(printf 'x%.0s' $(seq 300))"
opens "$work/stubs" "open.sh: screener, chat or nothing, not 'x; touch $work/pwned'" "x; touch $work/pwned"
opens "$work/bare" 'open.sh: messages is not installed'
[ ! -e "$work/pwned" ] || { echo "bar-widget: open.sh ran its argument" >&2; exit 1; }

# The widget asks which tools are installed by their names on the path: the path it runs with here holds what it
# needs for that, an xdg-open that only writes down what it was asked to open (the real one is never on it) and, in
# bin, only the tools the test puts there.
for tool in sh mkdir; do ln -s "$(command -v "$tool")" "$work/sys/$tool"; done
printf '#!/bin/sh\n{ for a in "$@"; do printf "[%%s]" "$a"; done; echo; } >>"%s"\n' "$work/browsed" >"$work/sys/xdg-open"
chmod +x "$work/sys/xdg-open"
qs=$(command -v qs)

# A Quickshell built with GTK (Omarchy's, from 0.3.2.r7) exits where GTK finds no display, offscreen or not: it
# gets a broadway display of its own, which nothing shows.
gdk=()
if command -v broadwayd >/dev/null; then
  display=$((100 + $$ % 800))
  for _ in $(seq 40); do
    if ! (exec 3<>"/dev/tcp/127.0.0.1/$((8080 + display))") 2>/dev/null; then
      break
    fi
    display=$((100 + (display - 100 + 1) % 800))
  done
  XDG_RUNTIME_DIR="$work/run" broadwayd ":$display" >/dev/null 2>&1 &
  broadway=$!
  gdk=(GDK_BACKEND=broadway "BROADWAY_DISPLAY=:$display")
fi
# Starts the shell in $work/shell with a home of its own and only the stand-in programs, with what is given added to
# its environment.
start_shell() { # [NAME=value]...
  : >"$work/log"
  env -u WAYLAND_DISPLAY -u DISPLAY HOME="$work/home" XDG_RUNTIME_DIR="$work/run" XDG_CACHE_HOME="$work/home/cache" \
    XDG_CONFIG_HOME="$work/home/config" XDG_STATE_HOME="$work/home/state" XDG_DATA_HOME="$work/home/data" \
    PATH="$work/bin:$work/sys" "$@" \
    "${gdk[@]}" QT_QPA_PLATFORM=offscreen "$qs" --no-color -p "$work/shell" >>"$work/log" 2>&1 &
  shell=$!
}
start_shell MESSAGES_TEST_BAR=1 MESSAGES_TEST_OLD_AFTER=3

# A line as a sync writes it: whole beside the file, then moved over it.
say() { # messenger accounts-json [age-in-seconds]
  mkdir -p "$work/run/messages"
  printf '{"at":%s,"folder":"/home/alex/%s","accounts":%s}' $(($(date +%s) - ${3:-0})) "$1" "$2" \
    >"$work/run/messages/$1.json.part"
  mv "$work/run/messages/$1.json.part" "$work/run/messages/$1.json"
}
# What the widget last said of one kind has to become what is expected within the seconds given: far less than the
# half minute a poll took.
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
# Its `standing | tooltip`, what the card reads, text after text, and the last command the widget handed the bar.
shows() { last standing "$1" "$2"; }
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
# The widget and its card loaded and ran without an error, so far.
clean() { # where
  if grep -E 'Failed to load|is not installed|unavailable|TypeError|ReferenceError|is not a type|Unable to assign|non-existent property' "$work/log"; then
    echo "bar-widget: the widget did not load cleanly $1" >&2
    exit 1
  fi
}
# What the stand-in xdg-open was asked to open, a line each time, has to become what is expected within the seconds
# given.
browsed() { # seconds expected
  local got=
  for _ in $(seq $(($1 * 10))); do
    got=$(cat "$work/browsed" 2>/dev/null || true)
    [ "$got" = "$2" ] && return
    sleep 0.1
  done
  echo "bar-widget: xdg-open was asked to open '$got', expected '$2'" >&2
  exit 1
}
none='stopped dim | Messages: not saving'
bare="stopped dim | Messages isn't installed"

# No tool and no app is installed, no sync has written, and the folder is not there: the widget says so, and makes
# the folder to watch for the first line.
shows 10 "$bare"
for _ in $(seq 100); do
  [ -d "$work/run/messages" ] && break
  sleep 0.1
done
[ -d "$work/run/messages" ] || { echo "bar-widget: the widget did not make the folder it watches" >&2; exit 1; }
clean 'with nothing installed'
# A sync runs only where its tool is installed: one is, until the card is tried without.
printf '#!/bin/sh\n' >"$work/bin/wacli"
chmod +x "$work/bin/wacli"
ask look
shows 5 "$none"
# so that the watches are set before the first line, as they are long before a sync's
sleep 0.5

# One messenger, one account: it speaks for itself.
say whatsapp '[{"name":"+15551234567","state":"connecting","unread":0}]'
shows 5 'connecting dim | WhatsApp: connecting'
say whatsapp '[{"name":"+15551234567","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: connected'
# Unread chats light it, in the bar's own active colour.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":3}]'
shows 5 'unread 3 lit | WhatsApp: 3 unread'
say whatsapp '[{"name":"+15551234567","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: connected'

# Several accounts are named, and their unread chats add up.
say whatsapp '[{"name":"Personal","state":"connected","unread":2},{"name":"Work","state":"connected","unread":0}]'
shows 5 'unread 2 lit | WhatsApp: Personal 2 unread, Work connected'
# One that was unlinked wants a person, whatever the others say.
say whatsapp '[{"name":"Personal","state":"connected","unread":2},{"name":"Work","state":"unlinked","unread":0}]'
shows 5 'attention 2 lit | WhatsApp: Personal 2 unread, Work needs linking'
say whatsapp '[{"name":"Personal","state":"stopped","unread":0}]'
shows 5 'attention lit | WhatsApp: stopped, its doctor command says why'

# A second messenger is shown beside the first as soon as its own sync writes, and counts the same way.
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: connected'
say telegram '[{"name":"Alex","state":"connected","unread":1}]'
shows 5 'unread 1 lit | WhatsApp: connected · Telegram: 1 unread'
say signal '[{"name":"+15551234567","state":"connecting","unread":0}]'
shows 5 'unread 1 lit | WhatsApp: connected · Signal: connecting · Telegram: 1 unread'
# The number is the unread chats of every messenger and account, and a bar has room for two digits.
say whatsapp '[{"name":"Personal","state":"connected","unread":97},{"name":"Work","state":"connected","unread":1}]'
shows 5 'unread 99 lit | WhatsApp: Personal 97 unread, Work 1 unread · Signal: connecting · Telegram: 1 unread'
say whatsapp '[{"name":"Personal","state":"connected","unread":98},{"name":"Work","state":"connected","unread":1}]'
shows 5 'unread 99+ lit | WhatsApp: Personal 98 unread, Work 1 unread · Signal: connecting · Telegram: 1 unread'
# Someone waiting in the Screener lights it too, and is not counted as unread.
say whatsapp '[{"name":"Personal","state":"connected","unread":0,"waiting":2,"screener":[{"name":"Sam Rivera"}]}]'
say telegram '[{"name":"Alex","state":"connected","unread":0}]'
rm "$work/run/messages/signal.json"
shows 5 'saving lit | WhatsApp: connected · Telegram: connected'
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
say signal '[{"name":"+15551234567","state":"connecting","unread":0}]'
shows 5 'connecting dim | WhatsApp: connected · Signal: connecting · Telegram: connected'
# One that ends removes its line, and leaves the others on show.
rm "$work/run/messages/telegram.json" "$work/run/messages/signal.json"
shows 5 'saving | WhatsApp: connected'

# A line from an older or newer tool: a field that is missing counts as empty, one that is new is passed over,
# and a state this widget has no word for is shown as the sync wrote it.
say whatsapp '[{"name":"Personal","state":"connected","pinned":true}]'
shows 5 'saving | WhatsApp: connected'
say whatsapp '[{"name":"Personal","state":"napping","unread":0},{"name":"Work","state":"connected","unread":0}]'
shows 5 'connecting dim | WhatsApp: Personal napping, Work connected'
# Whatever else the line holds: an account that is no object is passed over, a count below nothing is none, one
# past any account's is cut, and a state shaped like markup is shown as text.
say whatsapp '[null,{"name":"Work","state":"connected","unread":-5},{"name":"Home","state":"connected","unread":2}]'
shows 5 'unread 2 lit | WhatsApp: Work connected, Home 2 unread'
say whatsapp '[{"name":"Personal","state":"connected","unread":1e10}]'
shows 5 'unread 99+ lit | WhatsApp: 999999 unread'
say whatsapp '[{"name":"Personal","state":"<b>napping</b>","unread":0},{"name":"Work","state":"connected","unread":0}]'
shows 5 'connecting dim | WhatsApp: Personal ‹b›napping‹/b›, Work connected'
# A %1 in an account's name is part of the name, not a place for the next word.
say whatsapp '[{"name":"A %1","state":"connected","unread":1},{"name":"Work","state":"connected","unread":0}]'
shows 5 'unread 1 lit | WhatsApp: A %1 1 unread, Work connected'

# A sync that was killed: its last line is one second from old, and nothing more is written.
say whatsapp '[{"name":"Personal","state":"connected","unread":1}]' 2
shows 5 'unread 1 lit | WhatsApp: 1 unread'
shows 8 "$none"
# A line that says it was written in the future goes old as one written now would, once nothing more is written.
say whatsapp '[{"name":"Personal","state":"connected","unread":2}]' -100000
shows 5 'unread 2 lit | WhatsApp: 2 unread'
shows 10 "$none"
# One that comes back is believed at once.
say whatsapp '[{"name":"Personal","state":"connected","unread":0}]'
shows 5 'saving | WhatsApp: connected'
# A line that is no JSON reads as no sync, not as the one before.
printf 'half a li' >"$work/run/messages/whatsapp.json"
shows 5 "$none"

# The card a click drops from the bar. Its buttons and rows hand the bar a command; here they are clicked by what
# they read.
there=$work/shell/plugin
setup="omarchy-launch-floating-terminal-with-presentation 'bash '\\''$there/setup.sh'\\'''"
missing="Chats open in the Messages app, which this computer doesn't have yet: the messages package."
install='Install Messages…'
rm "$work/run/messages/whatsapp.json"
shows 5 "$none"
# A tool is installed and nothing saves: the setup turns it on. The app is not installed: the card says what opens
# the chats, and where to get it.
reads 5 "Messages | NOTHING IS SAVING | $missing | $install | Set up"
ask 'click Set up'
ran 5 "$setup"
# Nothing is installed: the install page is the one way on, opened in the browser at its fixed address.
rm "$work/bin/wacli"
ask look
shows 5 "$bare"
reads 5 "Messages | NO MESSENGER IS INSTALLED | $install"
ask "click $install"
browsed 5 '[https://github.com/ferdousbhai/messages-for-omarchy#install]'
# One account, nothing unread, and the Messages app not installed: the card says what opens the chats.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":0}]'
reads 5 "Messages | ALL CONNECTED | $missing | $install"
# With the app installed the note is gone. The widget looks for it as the card opens.
printf '#!/bin/sh\n' >"$work/bin/messages"
chmod +x "$work/bin/messages"
ask look
reads 5 'Messages | ALL CONNECTED | Open Messages'
# With no chat to click, the app has a button; the card's title opens it too.
ask 'click Open Messages'
ran 5 "bash '$there/open.sh'"
ask 'click nothing at all'
ran 5 'nothing reads nothing at all'
ask 'click Messages'
ran 5 "bash '$there/open.sh'"
# An unread chat is who it is and, under that, the start of its newest message; in a group, with who wrote it. A file with
# no words of its own is said to be one. One more chat than the line names is counted.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":3,"chats":[{"name":"Dana Lee","at":300,"id":"14155550100@s.whatsapp.net","from":"Dana Lee","kind":"text","text":"at one"},{"name":"Book club","at":200,"id":"120363000000000009@g.us","from":"Omar Haddad","kind":"media"}]}]'
reads 5 'Messages | 3 UNREAD CHATS | Dana Lee | at one | Book club | Omar Haddad: Attachment | and 1 more'
# A click on a chat opens that chat: its messenger, its account's folder and its ID, and never its name.
ask 'click Book club'
ran 5 "bash '$there/open.sh' chat whatsapp '+15551234567' '120363000000000009@g.us'"
ask 'click at one'
ran 5 "bash '$there/open.sh' chat whatsapp '+15551234567' '14155550100@s.whatsapp.net'"
# A %1 in who wrote it is part of the name, not a place for the message.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":1,"chats":[{"name":"Book club","at":300,"id":"120363000000000009@g.us","from":"Rex %1","kind":"text","text":"see %2 you"}]}]'
reads 5 'Messages | 1 UNREAD CHAT | Book club | Rex %1: see %2 you'
# A tool from before 0.30.0 names the chats and no more: the names stand alone, and a click opens the app as it was.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":3,"chats":[{"name":"Dana Lee"},{"name":"Book club"}]}]'
reads 5 'Messages | 3 UNREAD CHATS | Dana Lee | Book club | and 1 more'
ask 'click Book club'
ran 5 "bash '$there/open.sh'"
# One from before the names says how many and no more: the count stands alone.
say whatsapp '[{"name":"+15551234567","state":"connected","unread":3}]'
reads 5 'Messages | 3 UNREAD CHATS | Open Messages'
# Names that are no names are passed over, whatever shape the line gives them, and so is whatever else is not the
# text it should be.
say whatsapp '[{"name":"Personal","state":"connected","unread":2,"chats":[null,7,{"name":9},{"name":""},{"title":"x"},{"name":"Sam","at":"soon","id":7,"from":{"x":1},"kind":["text"],"text":9}]},{"name":"Work","state":"connected","unread":1,"chats":"Noor"}]'
reads 5 'Messages | 3 UNREAD CHATS | Sam | and 2 more'
ask 'click nothing at all'
ran 5 'nothing reads nothing at all'
ask 'click Sam'
ran 5 "bash '$there/open.sh'"
# A name and a message are someone else's to choose: markup in them stays the text it is, a quote ends nothing,
# and a long one is cut. An ID or an account's folder with a quote in it is still one argument.
long=$(printf 'x%.0s' $(seq 300))
tricky="'; touch $work/pwned; '"
say whatsapp "$(jq -cn --arg long "$long" --arg quote "$tricky" \
  '[{name:$quote,state:"connected",unread:3,chats:[{name:"<b>Bold</b> <img src=\"file:///etc/passwd\">",id:$quote,from:"<i>Rex</i>",kind:"text",text:"<img src=x> hello"},{name:$quote,id:"2",kind:"text",text:$long},{name:$long,id:$long}]},{name:"Work",state:"connected",unread:0}]')"
reads 5 "Messages | 3 UNREAD CHATS | <b>Bold</b> <img src=\"file:///etc/passwd\"> | <i>Rex</i>: <img src=x> hello | $tricky | ${long:0:160} | ${long:0:120}"
ask "click <i>Rex</i>: <img src=x> hello"
quoted="''\\''; touch $work/pwned; '\\'''"
ran 5 "bash '$there/open.sh' chat whatsapp $quoted $quoted"
# An ID longer than any tool's is not handed on: the app opens as it was.
ask "click ${long:0:120}"
ran 5 "bash '$there/open.sh'"
# An account's folder is handed on whole, however much of its name is shown; one longer than a folder's name can be
# is not, and the app opens as it was.
folder=$(printf 'f%.0s' $(seq 200))
say whatsapp "$(jq -cn --arg f "$folder" '[{name:$f,state:"connected",unread:1,chats:[{name:"Kim Park",id:"k1"}]}]')"
reads 5 'Messages | 1 UNREAD CHAT | Kim Park'
ask 'click Kim Park'
ran 5 "bash '$there/open.sh' chat whatsapp '$folder' 'k1'"
say whatsapp "$(jq -cn --arg f "$long" '[{name:$f,state:"connected",unread:1,chats:[{name:"Kim Lee",id:"k1"}]}]')"
reads 5 'Messages | 1 UNREAD CHAT | Kim Lee'
ask 'click Kim Lee'
ran 5 "bash '$there/open.sh'"
plain
# More unread chats than the card has room for: the first six, and how many more.
say whatsapp "$(jq -cn '[{name:"Personal",state:"connected",unread:25,chats:[range(1;21) | {name:"Chat \(.)"}]}]')"
reads 5 'Messages | 25 UNREAD CHATS | Chat 1 | Chat 2 | Chat 3 | Chat 4 | Chat 5 | Chat 6 | and 19 more'
# An account to link again comes first in the summary, and the setup is offered.
say whatsapp '[{"name":"Personal","state":"connected","unread":1,"chats":[{"name":"Dana Lee"}]},{"name":"Work","state":"unlinked","unread":0}]'
reads 5 'Messages | WHATSAPP NEEDS LINKING · 1 UNREAD CHAT | Dana Lee | Set up'
ask 'click Set up'
ran 5 "$setup"
# One that stopped says where the reason is.
say whatsapp '[{"name":"Personal","state":"stopped","unread":0}]'
reads 5 'Messages | WHATSAPP STOPPED | Open Messages | WhatsApp stopped. Run wacli doctor in a terminal to see why.'
# Two messengers are one list: the chat written to last first, whichever messenger it is in.
say whatsapp '[{"name":"Personal","state":"connected","unread":2,"chats":[{"name":"Book club","at":300},{"name":"Dana Lee","at":100}]}]'
say telegram '[{"name":"Alex","state":"connected","unread":1,"chats":[{"name":"Noor Haddad","at":200,"id":"user7","from":"Noor Haddad","kind":"text","text":"Back on Friday"}]}]'
reads 5 'Messages | 3 UNREAD CHATS | Book club | Noor Haddad | Back on Friday | Dana Lee'
ask 'click Noor Haddad'
ran 5 "bash '$there/open.sh' chat telegram 'Alex' 'user7'"
# A tool that gives no times keeps its line's order, after the chats that have one.
say telegram '[{"name":"Alex","state":"connected","unread":1,"chats":[{"name":"Noor Haddad"}]}]'
reads 5 'Messages | 3 UNREAD CHATS | Book club | Dana Lee | Noor Haddad'
# Chats that wait in the Screener are counted apart and never shown, whatever the line says of them, and have
# their own way in.
say telegram '[{"name":"Alex","state":"connected","unread":1,"chats":[{"name":"Noor Haddad"}],"waiting":2,"screener":[{"name":"Free Coins Daily","text":"Tap the link"},{"name":"Rex"}]}]'
reads 5 'Messages | 3 UNREAD CHATS · 2 WAITING | Book club | Dana Lee | Noor Haddad | Open Screener'
ask 'click Open Screener'
ran 5 "bash '$there/open.sh' screener"
# A messenger whose tool is installed and whose sync is not running is there to be set up. The widget looks for
# the tools as the card opens.
rm "$work/run/messages/telegram.json"
printf '#!/bin/sh\n' >"$work/bin/sigcli"
chmod +x "$work/bin/sigcli"
ask look
reads 5 'Messages | 2 UNREAD CHATS · SIGNAL NOT SAVING | Book club | Dana Lee | Set up'
ask 'click Set up'
ran 5 "$setup"
rm "$work/run/messages/whatsapp.json"
reads 5 'Messages | NOTHING IS SAVING | Open Messages | Set up'
rm "$work/bin/sigcli" "$work/bin/messages"
ask look
reads 5 "Messages | NO MESSENGER IS INSTALLED | $install"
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
  start_shell
  shows 15 "$bare"
  for _ in $(seq 100); do
    [ -d "$work/run/messages" ] && break
    sleep 0.1
  done
  sleep 0.5
  reads 8 "Messages | NO MESSENGER IS INSTALLED | $install"
  say whatsapp '[{"name":"Personal","state":"connected","unread":2,"chats":[{"name":"Dana Lee"},{"name":"<img src=x>"}]},{"name":"Work","state":"unlinked","unread":0}]'
  shows 8 'attention 2 lit | WhatsApp: Personal 2 unread, Work needs linking'
  reads 8 "Messages | WHATSAPP NEEDS LINKING · 2 UNREAD CHATS | Dana Lee | <img src=x> | $missing | $install | Set up"
  say telegram '[{"name":"<b>Alex</b>","state":"connected","unread":1,"chats":[{"name":"Kim Park","at":9,"id":"user9","from":"Kim Park","kind":"text","text":"<u>Photos</u> are up"}]},{"name":"Work","state":"connected","unread":0}]'
  shows 8 'attention 3 lit | WhatsApp: Personal 2 unread, Work needs linking · Telegram: ‹b›Alex‹/b› 1 unread, Work connected'
  reads 8 "Messages | WHATSAPP NEEDS LINKING · 3 UNREAD CHATS | Kim Park | <u>Photos</u> are up | Dana Lee | <img src=x> | $missing | $install | Set up"
  plain
  clean "on the Omarchy shell at $real"
  echo "bar-widget: also passed on the Omarchy shell at $real"
else
  echo "bar-widget: no Omarchy shell at $real, so only the stand-ins were tried"
fi

echo "bar-widget: passed"
