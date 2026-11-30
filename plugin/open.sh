#!/bin/bash
# What the Messages card runs to open a messenger's own app: for its "Open"
# button and for a click on a chat with unread messages. Each is started the
# way Omarchy itself starts it, so a window that is open already is brought
# forward instead of a second one made; where Omarchy has no way to start it
# here, the messenger's folder of saved chats is opened instead.
#
#   open.sh whatsapp|telegram|signal [folder]
#
# The messenger is one of those three words and nothing else is read from
# the card: no name of a chat or an account ever reaches a command.
set -u

messenger=${1:-} folder=${2:-}

have() { command -v "$1" >/dev/null 2>&1; }

case $messenger in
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
    echo "open.sh: whatsapp, telegram or signal, not '$messenger'" >&2
    exit 2
    ;;
esac

if [[ -n $folder && -d $folder ]]; then
  exec xdg-open "$folder"
fi
echo "open.sh: no app for $messenger here, and no folder to open instead" >&2
exit 1
