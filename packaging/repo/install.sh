#!/bin/bash
# Install Messages for Omarchy (wacli: WhatsApp chats kept as iPhone-style
# export folders; tgcli: Telegram chats kept as Telegram-Desktop-style export
# folders; sigcli: Signal messages kept as a folder in Signal's own export
# format; messages: the app that shows all three in one window) from its
# signed package repository, and keep it updating with the system:
#
#   sudo bash install.sh            # every tool, and the app
#   sudo bash install.sh tgcli      # just one tool
#
# The README gives the two lines that download a release's copy of this file
# and run it only if its SHA-256 is the one written there.
#
# With no arguments it installs DEFAULT_PACKAGES below: every tool and the
# app. Name packages to install only those. Each release also carries
# install-wacli.sh, install-tgcli.sh, install-sigcli.sh and
# install-messages.sh: this script with DEFAULT_PACKAGES set to that one
# package (bin/release writes them). A tool you did not install is never added by an
# update of another.
#
# Every step is idempotent, so re-running is safe. It trusts the
# package-signing key (checked against the fingerprint pinned below), adds the
# one [messages-for-omarchy] repository that holds every package, installs an
# Omarchy hook that restores it after `omarchy refresh pacman` rewrites
# /etc/pacman.conf, and installs the packages. Where an install from before
# 0.29.1 left the repository under its first name, [wacli], that entry is
# taken out before the new one is added (every release still publishes the old
# name too, for installs that never run this again). It does not start a sync
# service: link the account first (see the end). It installs each tool's
# agent skill for the desktop user (`<tool> skill remove` takes it out), and
# brings a tool that was already installed up to the repository's version.
set -euo pipefail

REPO=messages-for-omarchy
# The repository's name before 0.29.1.
OLD_REPO=wacli
RELEASES=${WACLI_RELEASES_URL:-https://github.com/ferdousbhai/messages-for-omarchy/releases/latest/download}
SIGNING_KEY_FINGERPRINT=52130299581DAD685226900CA89CA1A6A1E74251
PACKAGES=(wacli tgcli sigcli messages)
# The ones that are not a tool: no account to link, no sync, no agent skill.
APPS=(messages)
# What a run with no arguments installs. bin/release rewrites this one line
# for the per-tool installers.
DEFAULT_PACKAGES=("${PACKAGES[@]}")

# --- add_signed_repo (shared) ---
# Trust a project's package-signing key (checked against the pinned
# fingerprint), add its signed pacman repository, and keep the repository
# across `omarchy refresh pacman`, which rewrites /etc/pacman.conf from
# Omarchy's defaults and then runs the user's pre-refresh-pacman hooks.
# Works as root (`sudo bash`) or as a desktop user (sudo inside). Other
# installers carry copies, each pinned by its repository's test; a copy
# is only as safe as its last port, so carry a change to every one.
add_signed_repo() {
  local name="$1" release="$2" fingerprint="$3"
  local conf="/etc/pacman.d/$name.conf" include="Include = /etc/pacman.d/$name.conf"
  local sudo='' key user home hook_dir as_user
  (( EUID == 0 )) || sudo=sudo
  key="$(mktemp)"
  if ! curl -fsSL "$release/$name-signing-key.asc" -o "$key"; then
    rm -f "$key"
    echo "Could not download the package-signing key from $release." >&2
    return 1
  fi
  # Exactly one primary key, and it is the pinned one: a subkey with the
  # pinned fingerprint, or a second primary bundled alongside, is refused.
  if ! gpg --batch --with-colons --show-keys "$key" 2>/dev/null | awk -F: -v pin="$fingerprint" '
    $1 == "fpr" && after_pub { primary = $10 }
    { after_pub = 0 }
    $1 == "pub" { pubs++; after_pub = 1 }
    END { exit !(pubs == 1 && primary == pin) }
  '; then
    rm -f "$key"
    echo "The downloaded key does not match the pinned fingerprint $fingerprint; nothing was changed." >&2
    return 1
  fi
  $sudo pacman-key --add "$key"
  $sudo pacman-key --lsign-key "$fingerprint"
  rm -f "$key"
  printf '[%s]\nSigLevel = Required DatabaseRequired\nServer = %s\n' "$name" "$release" | $sudo tee "$conf" >/dev/null
  # ARM updates replace [omarchy] and everything below its header up to
  # the next section. Keep our Include before repository sections so it
  # cannot be mistaken for part of [omarchy], even on an existing install.
  restore_repo_include() {
    local include=$1 temporary sudo=''
    (( EUID == 0 )) || sudo=sudo
    temporary=$(mktemp)
    awk -v repo_include="$include" '
      $0 == repo_include { next }
      !added && /^[[:space:]]*\[/ && !/^[[:space:]]*\[options\]/ {
        print repo_include
        added = 1
      }
      { print }
      END { if (!added) print repo_include }
    ' /etc/pacman.conf > "$temporary"
    if ! cmp -s "$temporary" /etc/pacman.conf; then
      # Whole or not at all: a new file beside it, renamed over it. Where that
      # cannot be (pacman.conf is itself a mount), written in place as before.
      local new=/etc/pacman.conf.new.$$
      # A link (a managed dotfile) is written through, not replaced by a file.
      if [[ -L /etc/pacman.conf ]] || ! { $sudo install -m 644 "$temporary" "$new" && $sudo mv -f "$new" /etc/pacman.conf; } 2>/dev/null; then
        $sudo rm -f "$new" 2>/dev/null || true
        $sudo tee /etc/pacman.conf < "$temporary" >/dev/null
      fi
    fi
    rm -f "$temporary"
  }
  restore_repo_include "$include"
  user="${SUDO_USER:-${USER:-$(id -un)}}"
  home="$(getent passwd "$user" | cut -d: -f6)" || home=''   # no such account: no hook
  if [[ -n $home && -d $home/.config/omarchy ]]; then
    # The home is the user's: write there as them, so a symlink in it cannot
    # turn root's write onto a system file.
    as_user=()
    if (( EUID == 0 )) && [[ $(id -u "$user") != 0 ]]; then
      as_user=(runuser -u "$user" --)
    fi
    hook_dir="$home/.config/omarchy/hooks/pre-refresh-pacman.d"
    "${as_user[@]}" mkdir -p "$hook_dir"
    # The user's shell reads the pipe it inherits (root's pipe cannot be
    # reopened by path once runuser drops privileges), and mv replaces the
    # hook file, never writing through a link there.
    {
      printf '%s\n' '#!/bin/bash' 'set -euo pipefail' \
        "# Restore the [$name] repository before Omarchy's ARM source rewrite."
      declare -f restore_repo_include
      printf 'restore_repo_include %q\n' "$include"
    } | "${as_user[@]}" bash -c 'umask 022; t=$(mktemp "$1.XXXXXX") && cat >"$t" && chmod 755 "$t" && mv -fT "$t" "$1"' _ "$hook_dir/$name"
  fi
  $sudo pacman -Sy
}
# --- end add_signed_repo ---

# Take out the repository entry an install from before 0.29.1 made under the
# old name: its hook first (it would put the Include back), then the Include,
# then the file the Include names. Called before adding the new one so
# pacman -Sy does not sync a stale entry.
remove_old_repo() {
  local name="$1" sudo='' user home as_user=()
  local conf="/etc/pacman.d/$name.conf"
  (( EUID == 0 )) || sudo=sudo
  user="${SUDO_USER:-${USER:-$(id -un)}}"
  home="$(getent passwd "$user" | cut -d: -f6)" || home=''
  if [[ -n $home ]]; then
    # The home is the user's: remove there as them.
    if (( EUID == 0 )) && [[ $(id -u "$user") != 0 ]]; then
      as_user=(runuser -u "$user" --)
    fi
    "${as_user[@]}" rm -f "$home/.config/omarchy/hooks/pre-refresh-pacman.d/$name"
  fi
  if grep -qxF "Include = $conf" /etc/pacman.conf; then
    # A link (a managed dotfile) is written through, not replaced by a file.
    $sudo sed -i --follow-symlinks "\\|^Include = $conf\$|d" /etc/pacman.conf
  fi
  if [[ -e $conf ]]; then
    $sudo rm -f "$conf"
    echo "Took out the [$name] repository, this one's earlier name"
  fi
}

# Everything runs from main, called on the last line, so a download cut
# short while piped into bash runs nothing at all.
main() {
  local pkg sudo='' wanted=("$@") user home
  (( EUID == 0 )) || sudo=sudo
  if ! command -v pacman >/dev/null; then
    echo "pacman not found: this installer is for Omarchy." >&2
    exit 1
  fi

  (( ${#wanted[@]} )) || wanted=("${DEFAULT_PACKAGES[@]}")
  for pkg in "${wanted[@]}"; do
    if [[ " ${PACKAGES[*]} " != *" $pkg "* ]]; then
      # Exit 1, as every failure of Omarchy's command lines does.
      echo "Unknown package '$pkg'. Choose from: ${PACKAGES[*]}" >&2
      exit 1
    fi
  done

  # ARM needs a separate database.
  case "$(uname -m)" in
    x86_64) ;;
    aarch64) REPO+=-aarch64; OLD_REPO+=-aarch64 ;;
    *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
  esac

  remove_old_repo "$OLD_REPO"
  echo "Adding the [$REPO] repository"
  add_signed_repo "$REPO" "$RELEASES" "$SIGNING_KEY_FINGERPRINT"

  echo "Installing ${wanted[*]}"
  if command -v omarchy-pkg-add >/dev/null; then
    # Omarchy refuses direct `pacman -Syu` (system upgrades go through `omarchy update`), so install
    # the way Omarchy installs its own apps; the next `omarchy update` brings everything current.
    omarchy-pkg-add "${wanted[@]}"
    # omarchy-pkg-add only adds what is missing. A tool that was already
    # installed is brought to this repository's version (nothing is done
    # where it is current).
    $sudo pacman -S --needed --noconfirm "${wanted[@]}"
  else
    # Upgrade and install in one transaction: add_signed_repo has just synced every database, and
    # installing from those without upgrading is a partial upgrade.
    $sudo pacman -Syu --needed --noconfirm "${wanted[@]}"
  fi

  # A tool built with `go install` / `make install`, or its copy of the service, would
  # shadow the package's. Point them out; never remove someone's files.
  user="${SUDO_USER:-${USER:-$(id -un)}}"
  home="$(getent passwd "$user" | cut -d: -f6)" || home=''
  for pkg in "${wanted[@]}"; do
    if [[ -n $home && -e $home/.local/bin/$pkg ]]; then
      cat <<EOT

Note: $home/.local/bin/$pkg (an earlier go install) comes before /usr/bin/$pkg
on PATH. Remove it to use the package: rm ~/.local/bin/$pkg
EOT
    fi
    if [[ -n $home && -e $home/.config/systemd/user/$pkg-sync.service ]]; then
      cat <<EOT

Note: $home/.config/systemd/user/$pkg-sync.service overrides the packaged service.
To use the package's (which runs /usr/bin/$pkg), as yourself:
  systemctl --user disable $pkg-sync
  rm ~/.config/systemd/user/$pkg-sync.service && systemctl --user daemon-reload
  systemctl --user enable $pkg-sync && systemctl --user restart $pkg-sync
EOT
    fi
  done

  # Each tool's agent skill, for the desktop user and as them: coding agents
  # then know where the chats are kept and how to send. A skill of that name
  # the tool did not install is left alone.
  local as_user=() skills=() no_skill=()
  if (( EUID == 0 )) && [[ -n $home && $(id -u "$user") != 0 ]]; then
    as_user=(runuser -u "$user" --)
  fi
  for pkg in "${wanted[@]}"; do
    [[ " ${APPS[*]} " != *" $pkg "* ]] || continue
    if [[ -n $home ]] && "${as_user[@]}" env HOME="$home" PATH="$PATH:/usr/bin" "$pkg" skill install >/dev/null 2>&1; then
      skills+=("$pkg")
    else
      no_skill+=("$pkg")
    fi
  done

  echo
  echo "Done."
  local saving=0
  for pkg in "${wanted[@]}"; do
    case $pkg in
      wacli) echo 'Link WhatsApp (scan the QR code with your phone): wacli auth' ;;
      tgcli) echo 'Link Telegram (type the login code it sends you): tgcli auth' ;;
      sigcli) echo 'Link Signal (scan the QR code with your phone): sigcli auth' ;;
      messages)
        echo 'Every chat in one window: Messages in the app launcher, or: messages'
        continue ;;
    esac
    echo "  then keep saving in the background: systemctl --user enable --now $pkg-sync"
    saving=1
  done
  # Only a tool saves anything; the app alone has nothing to keep running.
  if (( saving )); then
    cat <<'EOT'
Keep saving while you're logged out: loginctl enable-linger "$USER"
EOT
  fi
  echo 'Messages in the bar: omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable'
  if (( ${#skills[@]} )); then
    echo "Coding agents have the skill of: ${skills[*]} (take one out with: <tool> skill remove)"
  fi
  if (( ${#no_skill[@]} )); then
    printf 'The agent skill was not installed for: %s. To see why:' "${no_skill[*]}"
    printf ' %s skill install;' "${no_skill[@]}" | sed 's/;$//'
    echo
  fi
  echo 'Updates arrive with the rest of the system: omarchy update'
}

main "$@"
