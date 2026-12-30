#!/bin/bash
# Setting up the messengers, in a terminal: what "Set up" in the bar widget's
# card runs, and what the Messages app's Accounts dialog runs (the messages
# package installs it as /usr/lib/messages/setup.sh). For each messenger tool
# installed (wacli for WhatsApp, tgcli for Telegram, sigcli for Signal,
# gmsgcli for Google Messages, imsgcli for iMessage): link an account if one needs it (a QR code to
# scan with the phone, for Telegram the login code it sends, for Google
# Messages a Google sign-in, or for iMessage Bluetooth), then keep it saving in the background.
# The same steps as the README's, for a person rather than an agent.
set -euo pipefail

tools=(wacli:WhatsApp tgcli:Telegram sigcli:Signal gmsgcli:"Google Messages" imsgcli:iMessage)
installed=0
enabled=0

# How the tool stands: "linked" (at least one account, every one linked),
# "unlinked", or "failed" when its doctor gave no answer to read.
state() {
  local report
  report=$("$1" doctor --json 2>/dev/null) || true
  if ! jq -e '.data.accounts | type == "array"' <<< "$report" >/dev/null 2>&1; then
    echo failed
  elif jq -e '.data.accounts | length > 0 and all(.[]; .linked)' <<< "$report" >/dev/null 2>&1; then
    echo linked
  else
    echo unlinked
  fi
}

ask() { # question: yes unless answered n
  if command -v gum >/dev/null; then
    gum confirm "$1"
  else
    read -r -p "$1 [Y/n] " answer || return 1
    [[ ${answer:-y} != [nN]* ]]
  fi
}

# The answers are read with jq: without it nothing can be told apart.
if ! command -v jq >/dev/null; then
  echo "jq is needed to read what the tools report, and it is not installed."
  echo "Install it (omarchy pkg add jq), then run the setup again. Nothing was changed."
  exit 1
fi

for entry in "${tools[@]}"; do
  tool=${entry%%:*} name=${entry#*:}
  command -v "$tool" >/dev/null || continue
  installed=$((installed + 1))
  stopped=0
  case "$(state "$tool")" in
    failed)
      echo "$name: '$tool doctor' gave no answer, so nothing was changed. Run '$tool doctor' to see why."
      continue ;;
    unlinked)
      ask "Link $name now?" || continue
      # Linking needs the sync stopped: one process at a time talks to the messenger.
      if systemctl --user is-active --quiet "$tool-sync" 2>/dev/null; then
        if systemctl --user stop "$tool-sync" 2>/dev/null; then
          stopped=1
        fi
      fi
      "$tool" auth || echo "$name wasn't linked; run '$tool auth' to try again." ;;
  esac
  if [[ $(state "$tool") == linked ]]; then
    systemctl --user enable --now "$tool-sync"
    enabled=$((enabled + 1))
    echo "$name is saving into your $name folder."
  elif ((stopped)); then
    # Still not linked: the sync this script stopped goes back as it was.
    systemctl --user start "$tool-sync" 2>/dev/null || true
    enabled=$((enabled + 1))
    echo "$name's sync is running again, as before."
  fi
done

if ((installed == 0)); then
  echo "No messenger tool is installed: wacli, tgcli, sigcli, gmsgcli or imsgcli does the saving. To install one:"
  echo "  https://github.com/ferdousbhai/messages-for-omarchy#install"
  exit 1
fi

# Keep them saving while you're logged out.
if ((enabled > 0)); then
  loginctl enable-linger "${USER:-$(id -un)}" || true
fi
