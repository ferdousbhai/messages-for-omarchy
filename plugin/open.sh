#!/bin/bash
# What the Messages card runs: the Messages app (the `messages` package) for
# "Open Messages", "Open Screener" and a click on a chat, and where that is
# not installed, a messenger's own app. The app is one process: started again
# it shows the window it has, and a window that is open already is brought
# forward first, since the compositor does not let a program take the focus
# by itself. A messenger's own is started the way Omarchy itself starts it;
# where Omarchy has no way to start it here, the messenger's folder of saved
# chats is opened instead.
#
#   open.sh messages [screener]
#   open.sh whatsapp|telegram|signal [folder]
#
# Only those fixed words, and a messenger's folder as its sync wrote it, are
# read from the card: no name of a chat or an account ever reaches a command.
set -u

messenger=${1:-} folder=${2:-}

have() { command -v "$1" >/dev/null 2>&1; }

case $messenger in
  messages)
    case $folder in
      '') link=() ;;
      screener) link=(messages:screener) ;;
      *)
        echo "open.sh: messages takes screener or nothing, not '$folder'" >&2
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
    ;;
  whatsapp)
    # Omarchy's Super Shift Alt G: the web app, or its window if there is one.
    have omarchy-launch-or-focus-webapp && exec omarchy-launch-or-focus-webapp WhatsApp https://web.whatsapp.com/
    ;;
  signal)
    # Omarchy's Super Shift G. Where Signal Desktop is missing that offers to
    # install it, which nobody asked for by opening a chat: only where it is.
    have omarchy-launch-signal && [[ -x /usr/bin/signal-desktop ]] && exec omarchy-launch-signal
    ;;
  telegram)
    # Omarchy gives Telegram Desktop no key: its window if there is one, else
    # the program of its desktop entry, started as the app launcher starts one.
    if have omarchy-launch-or-focus; then
      for app in Telegram telegram-desktop; do
        have "$app" && exec omarchy-launch-or-focus org.telegram.desktop "uwsm-app -- $app"
      done
    fi
    ;;
  *)
    echo "open.sh: messages, whatsapp, telegram or signal, not '$messenger'" >&2
    exit 2
    ;;
esac

if [[ -n $folder && -d $folder ]]; then
  exec xdg-open "$folder"
fi
echo "open.sh: no app for $messenger here, and no folder to open instead" >&2
exit 1
