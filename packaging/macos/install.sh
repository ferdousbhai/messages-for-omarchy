#!/bin/bash
# Install wacli, tgcli, sigcli, gmsgcli and imsgcli on a Mac with Apple silicon, for
# this user only (no sudo):
#
#   bash install-macos.sh            # all of them
#   bash install-macos.sh wacli      # just one
#
# It downloads the latest release's archive, checks it against the SHA-256
# published with it, puts the tools in ~/.local/bin and a background service
# for each in ~/Library/LaunchAgents. Run it again to update. No service is
# started before you link an account; one that already runs is restarted.
set -euo pipefail

RELEASES=${MESSAGES_RELEASES_URL:-https://github.com/ferdousbhai/messages-for-omarchy/releases/latest/download}
TOOLS=(wacli tgcli sigcli gmsgcli imsgcli)
NAME=messages-for-omarchy-macos-arm64

[[ $(uname -s) == Darwin && $(uname -m) == arm64 ]] || { echo 'This installs on a Mac with Apple silicon.' >&2; exit 1; }
wanted=("$@")
(( $# )) || wanted=("${TOOLS[@]}")
for tool in "${wanted[@]}"; do
  [[ " ${TOOLS[*]} " == *" $tool "* ]] || { echo "No tool named $tool; there are: ${TOOLS[*]}" >&2; exit 1; }
done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for file in "$NAME.tar.gz" "$NAME.tar.gz.sha256"; do
  curl -fsSL "$RELEASES/$file" -o "$tmp/$file"
done
(cd "$tmp" && shasum -a 256 -c "$NAME.tar.gz.sha256" >/dev/null) || { echo 'The download does not match its checksum; nothing was installed.' >&2; exit 1; }
tar -C "$tmp" -xzf "$tmp/$NAME.tar.gz"

bin=$HOME/.local/bin
agents=$HOME/Library/LaunchAgents
logs=$HOME/Library/Logs
mkdir -p "$bin" "$agents" "$logs"
for tool in "${wanted[@]}"; do
  # Moved into place, so a running tool keeps the file it was started from.
  install -m 755 "$tmp/$NAME/$tool" "$bin/.$tool.new"
  mv -f "$bin/.$tool.new" "$bin/$tool"
  label=com.ferdousbhai.$tool-sync
  plist=$agents/$label.plist
  rm -f "$tmp/plist"
  /usr/libexec/PlistBuddy \
    -c "Add :Label string $label" \
    -c 'Add :ProgramArguments array' \
    -c "Add :ProgramArguments:0 string $bin/$tool" \
    -c 'Add :ProgramArguments:1 string sync' \
    -c 'Add :ProgramArguments:2 string --follow' \
    -c 'Add :RunAtLoad bool true' \
    -c 'Add :KeepAlive dict' \
    -c 'Add :KeepAlive:SuccessfulExit bool false' \
    -c 'Add :ThrottleInterval integer 30' \
    -c 'Add :ExitTimeOut integer 90' \
    -c "Add :StandardOutPath string $logs/$tool-sync.log" \
    -c "Add :StandardErrorPath string $logs/$tool-sync.log" \
    "$tmp/plist" >/dev/null
  changed=1
  ! cmp -s "$tmp/plist" "$plist" || changed=
  [[ -z $changed ]] || install -m 644 "$tmp/plist" "$plist"
  if launchctl print "gui/$(id -u)/$label" >/dev/null 2>&1; then
    launchctl kickstart -k "gui/$(id -u)/$label"
    echo "$tool $("$bin/$tool" --version | awk '{print $NF}') (service restarted)"
  else
    echo "$tool $("$bin/$tool" --version | awk '{print $NF}')"
  fi
done

[[ :$PATH: == *":$bin:"* ]] || printf '\nAdd the tools to your PATH:\n  echo '\''export PATH="$HOME/.local/bin:$PATH"'\'' >> ~/.zprofile\n'
tool=${wanted[0]}
cat <<TEXT

Next, for each messenger ($tool here):
  $tool auth
  launchctl bootstrap gui/\$(id -u) ~/Library/LaunchAgents/com.ferdousbhai.$tool-sync.plist
  $tool skill install     # teach coding agents to use it
TEXT
