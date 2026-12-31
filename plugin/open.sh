#!/bin/bash
# What the Messages card runs: the Messages app (the `messages` package), for
# a click on the card's title, "Open Screener" and a click on a chat. The app is one
# process: started again it shows the window it has, and a window that is
# open already is brought forward first, since the compositor does not let a
# program take the focus by itself.
#
#   open.sh                                   the app, as it was
#   open.sh screener                          at its Screener
#   open.sh chat <messenger> <account> <id>   at that chat
#
# A chat is named by its messenger (whatsapp, telegram, signal,
# google-messages or imessage), its account's folder and its ID, as the sync wrote them in its line: never by
# its name, which is someone else's to choose. The account and the ID are
# handed to the app inside one link, letters, digits and . _ ~ - as they are
# and every other byte of them written as %XX, so nothing in them is an
# option, a path or a second argument; ones no tool would give are refused.
set -u

have() { command -v "$1" >/dev/null 2>&1; }

# One part of a link: letters, digits and . _ ~ - as they are, every other
# byte as %XX.
encoded() {
  local LC_ALL=C text=$1 out='' byte i
  for ((i = 0; i < ${#text}; i++)); do
    byte=${text:i:1}
    case $byte in
      [A-Za-z0-9._~-]) out+=$byte ;;
      *) printf -v byte '%%%02X' "'$byte"; out+=$byte ;;
    esac
  done
  printf '%s' "$out"
}

link=()
case ${1:-} in
  '') ;;
  screener) link=(messages:screener) ;;
  chat)
    messenger=${2:-} account=${3:-} id=${4:-}
    case $messenger in
      whatsapp|telegram|signal|google-messages|imessage) ;;
      *)
        echo "open.sh: whatsapp, telegram, signal, google-messages or imessage, not '$messenger'" >&2
        exit 2
        ;;
    esac
    for part in "$account" "$id"; do
      if [[ -z $part || ${#part} -gt 256 || $part == *[[:cntrl:]]* ]]; then
        echo "open.sh: not an account's folder and a chat's ID" >&2
        exit 2
      fi
    done
    link=("messages:chat/$messenger/$(encoded "$account")/$(encoded "$id")")
    ;;
  *)
    echo "open.sh: screener, chat or nothing, not '$1'" >&2
    exit 2
    ;;
esac

have messages || { echo "open.sh: messages is not installed" >&2; exit 1; }

# The window whose app id is exactly messages, as Omarchy's own launch-or-focus brings one forward.
if have hyprctl && have jq; then
  window=$(hyprctl clients -j 2>/dev/null | jq -r 'first(.[] | select(.class == "messages") | .address) // empty' 2>/dev/null)
  if [[ $window =~ ^0x[0-9a-f]+$ ]]; then
    hyprctl dispatch "hl.dsp.focus({ window = \"address:$window\" })" >/dev/null 2>&1 \
      || hyprctl dispatch focuswindow "address:$window" >/dev/null 2>&1
  fi
fi

launch=()
have uwsm-app && launch=(uwsm-app --)
exec setsid "${launch[@]}" messages "${link[@]}"
