#!/bin/bash
# What a click on the bar widget runs, in a terminal, when wacli isn't saving
# or an account was unlinked: link an account if one needs it (wacli shows the
# QR code to scan with the phone), then keep saving in the background. The
# same three steps as the README's, for a person rather than an agent.
set -euo pipefail

if ! command -v wacli >/dev/null; then
  echo "wacli isn't installed. The bar widget only shows what the wacli package does:"
  echo "  https://github.com/ferdousbhai/messages-for-omarchy#install"
  exit 1
fi

# Linking needs the sync stopped: one wacli at a time talks to WhatsApp.
systemctl --user stop wacli-sync 2>/dev/null || true

# No account yet, or one WhatsApp unlinked: link.
if ! wacli doctor --json 2>/dev/null |
  jq -e '.data.accounts | length > 0 and all(.[]; .linked)' >/dev/null; then
  wacli auth
fi

systemctl --user enable --now wacli-sync
# Keep it saving while you're logged out.
loginctl enable-linger "$USER"
echo "WhatsApp is saving into your WhatsApp folder."
