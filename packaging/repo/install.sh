#!/bin/bash
# Install Messages for Omarchy (wacli: WhatsApp chats kept as iPhone-style
# export folders; tgcli: Telegram chats kept as Telegram-Desktop-style export
# folders; sigcli: Signal messages kept as a folder in Signal's own export
# format; gmsgcli and imsgcli: an Android phone's and an iPhone's messages kept as
# chat folders; messages: the
# app that shows all of them in one window) from its signed package repository, and keep it updating with the system:
#
#   sudo bash install.sh            # every tool, and the app
#   sudo bash install.sh tgcli      # just one tool
#
# The README gives the command that runs it: one root shell downloads a
# release's copy of this file to a file of its own, checks its SHA-256 against
# the one written there, and runs that same file.
#
# With no arguments it installs DEFAULT_PACKAGES below: every tool and the
# app. Name packages to install only those. Each release also carries
# install-wacli.sh, install-tgcli.sh, install-sigcli.sh,
# install-gmsgcli.sh, install-imsgcli.sh and install-messages.sh: this script with DEFAULT_PACKAGES set to that one
# package (bin/release writes them). A tool you did not install is never added by an
# update of another.
#
# Every step is idempotent, so re-running is safe. It trusts the
# package-signing key from this release (checked against the fingerprint pinned
# below), installs the packages from this release's signed repository, adds an
# Omarchy refresh hook, and then points the repository at signed latest
# releases so `omarchy update` brings future versions (pass `--pin-release` to
# stay on this release). Where an install from before 0.29.1 left the
# repository under its first name, [wacli], that entry is taken out before the
# new one is added (every release still publishes the old name too, for
# installs that never run this again). It does not start a sync service: link
# the account first (see the end). Coding-agent skill registration is opt-in
# (`--with-skill`, or run `<tool> skill install`).
set -euo pipefail

TMPFILES=()
cleanup() {
  local f
  for f in ${TMPFILES[@]+"${TMPFILES[@]}"}; do
    [[ -n $f && ( -e $f || -L $f ) ]] || continue
    rm -f "$f" 2>/dev/null || { (( EUID != 0 )) && sudo rm -f "$f" 2>/dev/null; } || true
  done
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

REPO=messages-for-omarchy
# The repository's name before 0.29.1.
OLD_REPO=wacli
RELEASE_TAG=v0.41.2
PINNED_RELEASES=https://github.com/ferdousbhai/messages-for-omarchy/releases/download/$RELEASE_TAG
UPDATES_RELEASES=https://github.com/ferdousbhai/messages-for-omarchy/releases/latest/download
RELEASES=${WACLI_RELEASES_URL:-$PINNED_RELEASES}
SIGNING_KEY_FINGERPRINT=52130299581DAD685226900CA89CA1A6A1E74251
PACKAGES=(wacli tgcli sigcli gmsgcli imsgcli messages)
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
write_signed_repo_conf() {
  local name="$1" release="$2"
  local conf="/etc/pacman.d/$name.conf" sudo='' conf_tmp
  (( EUID == 0 )) || sudo=sudo
  conf_tmp="$($sudo mktemp "$conf.XXXXXX")"
  TMPFILES+=("$conf_tmp")
  printf '[%s]\nSigLevel = Required DatabaseRequired\nServer = %s\n' "$name" "$release" | $sudo tee "$conf_tmp" >/dev/null
  $sudo chmod 644 "$conf_tmp"
  $sudo mv -f "$conf_tmp" "$conf"
}

add_signed_repo() {
  local name="$1" release="$2" fingerprint="$3"
  local include="Include = /etc/pacman.d/$name.conf"
  local sudo='' key user home uid='' hook_dir
  local -a as_user=()
  (( EUID == 0 )) || sudo=sudo
  key="$(mktemp)"
  TMPFILES+=("$key")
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
  write_signed_repo_conf "$name" "$release"
  # ARM updates replace [omarchy] and everything below its header up to
  # the next section. Keep our Include before repository sections so it
  # cannot be mistaken for part of [omarchy], even on an existing install.
  # Runs in a subshell so its EXIT trap is self-contained when serialized into
  # the hook and never replaces the installer's own trap.
  restore_repo_include() (
    local repo_include=$1 temporary='' new='' run_sudo=''
    (( EUID == 0 )) || run_sudo=sudo
    trap '[[ -z $temporary ]] || rm -f "$temporary" 2>/dev/null || true; [[ -z $new || ( ! -e $new && ! -L $new ) ]] || $run_sudo rm -f "$new" 2>/dev/null || true' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    temporary=$(mktemp)
    awk -v repo_include="$repo_include" '
      $0 == repo_include { next }
      !added && /^[[:space:]]*\[/ && !/^[[:space:]]*\[options\]/ {
        print repo_include
        added = 1
      }
      { print }
      END { if (!added) print repo_include }
    ' /etc/pacman.conf > "$temporary"
    if ! cmp -s "$temporary" /etc/pacman.conf; then
      # Whole or not at all: a new file beside it, preserving ownership and
      # permissions, renamed over it. A symlink (a managed dotfile) or a
      # bind-mounted pacman.conf is written in place instead.
      if [[ ! -L /etc/pacman.conf ]] && new="$($run_sudo mktemp /etc/pacman.conf.XXXXXX 2>/dev/null)"; then
        if $run_sudo tee "$new" < "$temporary" >/dev/null 2>&1 \
          && $run_sudo chown --reference=/etc/pacman.conf "$new" 2>/dev/null \
          && $run_sudo chmod --reference=/etc/pacman.conf "$new" 2>/dev/null \
          && $run_sudo mv -f "$new" /etc/pacman.conf 2>/dev/null; then
          exit 0
        fi
        $run_sudo rm -f "$new" 2>/dev/null || true
      fi
      $run_sudo tee /etc/pacman.conf < "$temporary" >/dev/null
    fi
  )
  restore_repo_include "$include"
  user="${SUDO_USER:-${USER:-$(id -un)}}"
  home="$(getent passwd -- "$user" | cut -d: -f6)" || home=''   # no such account: no hook
  if [[ -n $home && -d $home/.config/omarchy ]]; then
    # The home is the user's: write there as them, so a symlink in it cannot
    # turn root's write onto a system file.
    if (( EUID == 0 )); then
      uid="$(id -u -- "$user" 2>/dev/null)" || uid=''
      [[ -z $uid || $uid == 0 ]] || as_user=(runuser -u "$user" --)
    fi
    if (( EUID != 0 )) || [[ -n $uid ]]; then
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
      } | "${as_user[@]}" bash -c 'set -euo pipefail; umask 022; t=$(mktemp "$1.XXXXXX"); trap '\''rm -f "$t"'\'' EXIT; cat >"$t" && chmod 755 "$t" && mv -fT "$t" "$1"' _ "$hook_dir/$name"
    fi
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
  home="$(getent passwd -- "$user" | cut -d: -f6)" || home=''
  if [[ -n $home ]]; then
    # The home is the user's: remove there as them.
    if (( EUID == 0 )) && [[ $(id -u -- "$user") != 0 ]]; then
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
  local pkg sudo='' user home uid='' with_skill=0 pin_release=0
  local -a wanted=()
  (( EUID == 0 )) || sudo=sudo
  if ! command -v pacman >/dev/null; then
    echo "pacman not found: this installer is for Omarchy." >&2
    exit 1
  fi

  while (( $# )); do
    case $1 in
      --with-skill) with_skill=1; shift ;;
      --pin-release) pin_release=1; shift ;;
      --) shift; wanted+=("$@"); break ;;
      -*) echo "Unknown option '$1'. Usage: install.sh [--with-skill] [--pin-release] [packages...]" >&2; exit 1 ;;
      smscli) wanted+=(gmsgcli); shift ;; # its name in 0.40.0
      *) wanted+=("$1"); shift ;;
    esac
  done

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

  # Initial installation used this release's pinned repository; now point future
  # `omarchy update` runs at signed latest releases unless `--pin-release` was asked.
  if (( ! pin_release )) && [[ -z ${WACLI_RELEASES_URL:-} && $RELEASES == "$PINNED_RELEASES" ]]; then
    write_signed_repo_conf "$REPO" "$UPDATES_RELEASES"
  fi

  # A tool built with `go install` / `make install`, or its copy of the service, would
  # shadow the package's. Point them out; never remove someone's files.
  user="${SUDO_USER:-${USER:-$(id -un)}}"
  home="$(getent passwd -- "$user" | cut -d: -f6)" || home=''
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

  # Coding-agent skill registration is opt-in (--with-skill), written for and as the desktop user.
  local as_user=() skills=() no_skill=() cli_tools=() missing_skills=()
  if (( EUID == 0 )) && [[ -n $home ]]; then
    uid="$(id -u -- "$user" 2>/dev/null)" || uid=''
    [[ -z $uid || $uid == 0 ]] || as_user=(runuser -u "$user" --)
  fi
  for pkg in "${wanted[@]}"; do
    [[ " ${APPS[*]} " != *" $pkg "* ]] || continue
    cli_tools+=("$pkg")
    if (( with_skill )); then
      if [[ -n $home ]] && "${as_user[@]}" env HOME="$home" PATH="$PATH:/usr/bin" "$pkg" skill install >/dev/null 2>&1; then
        skills+=("$pkg")
      else
        no_skill+=("$pkg")
      fi
    elif [[ -z $home ]] || ! "${as_user[@]}" test -f "$home/.agents/skills/$pkg/SKILL.md" 2>/dev/null; then
      missing_skills+=("$pkg")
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
      gmsgcli) echo 'Pair an Android phone (sign in with Google, then tap an emoji on the phone): gmsgcli auth' ;;
      imsgcli) echo 'Connect an iPhone over Bluetooth, once it is paired in the Bluetooth menu: imsgcli auth' ;;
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
  if [[ -z $home ]] || ! "${as_user[@]}" test -d "$home/.config/omarchy/plugins/ferdousbhai.messages" 2>/dev/null; then
    echo 'Messages in the bar: omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable'
  fi
  if (( with_skill )); then
    if (( ${#skills[@]} )); then
      echo "Coding agents have the skill of: ${skills[*]} (take one out with: <tool> skill remove)"
    fi
    if (( ${#no_skill[@]} )); then
      printf 'The agent skill was not installed for: %s. To see why:' "${no_skill[*]}"
      printf ' %s skill install;' "${no_skill[@]}" | sed 's/;$//'
      echo
    fi
  elif (( ${#missing_skills[@]} )); then
    printf 'Optional coding-agent skills:'
    printf ' %s skill install;' "${missing_skills[@]}" | sed 's/;$//'
    echo
  fi
  echo 'Updates arrive with the rest of the system: omarchy update'
}

main "$@"
