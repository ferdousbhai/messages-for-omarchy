#!/bin/bash
# What a click on the Messages bar widget runs, in a terminal, when nothing
# is saving or an account was unlinked. For each messenger tool installed
# (wacli for WhatsApp, tgcli for Telegram, sigcli for Signal): link an account
# if one needs it (a QR code to scan with the phone, or for Telegram the login
# code it sends), then keep
# it saving in the background. The same steps as the README's, for a person
# rather than an agent.
set -euo pipefail

tools=(wacli:WhatsApp tgcli:Telegram sigcli:Signal)
installed=0

# Whether the tool has at least one account and every one of them is linked.
linked() {
  "$1" doctor --json 2>/dev/null |
    jq -e '.data.accounts | length > 0 and all(.[]; .linked)' >/dev/null
}

ask() { # question: yes unless answered n
  if command -v gum >/dev/null; then
    gum confirm "$1"
  else
    read -r -p "$1 [Y/n] " answer
    [[ ${answer:-y} != [nN]* ]]
  fi
}

for entry in "${tools[@]}"; do
  tool=${entry%%:*} name=${entry#*:}
  command -v "$tool" >/dev/null || continue
  installed=$((installed + 1))
  if ! linked "$tool"; then
    ask "Link $name now?" || continue
    # Linking needs the sync stopped: one process at a time talks to the messenger.
    systemctl --user stop "$tool-sync" 2>/dev/null || true
    "$tool" auth || { echo "$name wasn't linked; run '$tool auth' to try again."; continue; }
  fi
  if linked "$tool"; then
    systemctl --user enable --now "$tool-sync"
    echo "$name is saving into your $name folder."
  fi
done

if ((installed == 0)); then
  echo "No messenger tool is installed. The bar widget only shows what they do:"
  echo "  https://github.com/ferdousbhai/messages-for-omarchy#install"
  exit 1
fi

# Keep them saving while you're logged out.
loginctl enable-linger "$USER"
